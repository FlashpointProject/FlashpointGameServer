package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/FlashpointProject/zipfs"
	"github.com/andybalholm/brotli"
	"github.com/elazarl/goproxy"
)

const htmlContent = `<html><body>Intentionally Empty File</body></html>`

type ServerSettings struct {
	RootPath             string            `json:"rootPath"`
	GameDataPath         string            `json:"gameDataPath"`
	LegacyPHPPath        string            `json:"legacyPHPPath"`
	LegacyCGIBINPath     string            `json:"legacyCGIBINPath"`
	LegacyHTDOCSPath     string            `json:"legacyHTDOCSPath"`
	PhpCgiPath           string            `json:"phpCgiPath"`
	UseInfinityServer    bool              `json:"useInfinityServer"`
	InfinityServerURL    string            `json:"infinityServerURL"`
	HandleLegacyRequests bool              `json:"handleLegacyRequests"`
	ExternalLegacyPort   string            `json:"externalLegacyPort"`
	ProxyPort            string            `json:"proxyPort"`
	ServerHTTPPort       string            `json:"serverHTTPPort"`
	UseMad4FP            bool              `json:"useMad4FP"`
	EnableHttpsProxy     bool              `json:"enableHttpsProxy"`
	AllowCrossDomain     bool              `json:"allowCrossDomain"`
	VerboseLogging       bool              `json:"verboseLogging"`
	ApiPrefix            string            `json:"apiPrefix"`
	OverridePaths        []string          `json:"overridePaths"`
	LegacyOverridePaths  []string          `json:"legacyOverridePaths"`
	ExternalFilePaths    []string          `json:"externalFilePaths"`
	ExtScriptTypes       []string          `json:"extScriptTypes"`
	ExtIndexTypes        []string          `json:"extIndexTypes"`
	ExtGzippeddTypes     []string          `json:"extGzippedTypes"`
	ExtMimeTypes         map[string]string `json:"extMimeTypes"`
	EnableHtaccess       bool              `json:"enableHtaccess"`
}

// ExtApplicationTypes is a map that holds the content types of different file extensions
var serverSettings ServerSettings
var proxy *goproxy.ProxyHttpServer
var cwd string

func initServer() {
	// Get the CWD of this application
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	cwd = filepath.Dir(exe)

	// Load the content types from the JSON file
	data, err := os.ReadFile(filepath.Join(cwd, "proxySettings.json"))
	if err != nil {
		panic(err)
	}

	// Unmarshal the JSON data (default values) into a Config struct
	err = json.Unmarshal(data, &serverSettings)
	if err != nil {
		panic(err)
	}

	// Match command-line flags to their respective values
	// TODO: Figure out a way to automate everything that's going on below
	// TODO: Improve descriptions
	// NOTE: If Go's basic types ever implement the Value interface flag.Var() can be used to avoid passing struct members twice
	flag.StringVar(&serverSettings.RootPath, "rootPath", serverSettings.RootPath, "The path that other relative paths use as a base")
	flag.StringVar(&serverSettings.GameDataPath, "gameRootPath", serverSettings.GameDataPath, "This is the path where to find the zips")
	flag.StringVar(&serverSettings.LegacyPHPPath, "legacyPHPPath", serverSettings.LegacyPHPPath, "This is the path for PHP")
	flag.StringVar(&serverSettings.LegacyCGIBINPath, "legacyCGIBINPath", serverSettings.LegacyCGIBINPath, "This is the path for CGI-BIN")
	flag.StringVar(&serverSettings.LegacyHTDOCSPath, "legacyHTDOCSPath", serverSettings.LegacyHTDOCSPath, "This is the path for HTDOCS")
	flag.StringVar(&serverSettings.PhpCgiPath, "phpCgiPath", serverSettings.PhpCgiPath, "Path to PHP CGI executable")
	flag.BoolVar(&serverSettings.UseInfinityServer, "useInfinityServer", serverSettings.UseInfinityServer, "Whether to use the infinity server or not")
	flag.StringVar(&serverSettings.InfinityServerURL, "infinityServerURL", serverSettings.InfinityServerURL, "The URL of the infinity server")
	flag.BoolVar(&serverSettings.HandleLegacyRequests, "handleLegacyRequests", serverSettings.HandleLegacyRequests, "Whether to handle legacy requests internally (true) or externally (false)")
	flag.StringVar(&serverSettings.ExternalLegacyPort, "externalLegacyPort", serverSettings.ExternalLegacyPort, "The port that the external legacy server is running on (if handling legacy is disabled).")
	flag.StringVar(&serverSettings.ProxyPort, "proxyPort", serverSettings.ProxyPort, "proxy listen port")
	flag.StringVar(&serverSettings.ServerHTTPPort, "serverHttpPort", serverSettings.ServerHTTPPort, "zip server http listen port")
	flag.BoolVar(&serverSettings.UseMad4FP, "UseMad4FP", serverSettings.UseMad4FP, "flag to turn on/off Mad4FP.")
	flag.BoolVar(&serverSettings.EnableHttpsProxy, "enableHttpsProxy", serverSettings.EnableHttpsProxy, "Whether to enable HTTPS proxying or not")
	flag.BoolVar(&serverSettings.AllowCrossDomain, "allowCrossDomain", serverSettings.AllowCrossDomain, "Whether to allow cross-domain requests")
	flag.BoolVar(&serverSettings.VerboseLogging, "verboseLogging", serverSettings.VerboseLogging, "should every proxy request be logged to stdout")
	flag.StringVar(&serverSettings.ApiPrefix, "apiPrefix", serverSettings.ApiPrefix, "apiPrefix is used to prefix any API call.")
	flag.BoolVar(&serverSettings.EnableHtaccess, "enableHtaccess", serverSettings.EnableHtaccess, "Enables GameZIP games to follow basic htaccess rewrite files")

	// Override default values with those for which a flag is set
	flag.Parse()

	// Ensure paths are absolute
	serverSettings.RootPath, err = filepath.Abs(strings.Trim(serverSettings.RootPath, "\""))
	if err != nil {
		fmt.Println("Failed to get absolute root path")
		panic(err)
	}

	makeConfigPathAbs := func(p *string) {
		if filepath.IsAbs(*p) {
			*p = filepath.Clean(*p)
		} else {
			*p = filepath.Join(serverSettings.RootPath, strings.Trim(*p, "\"")) // Join also calls Clean
		}
	}

	makeConfigPathAbs(&serverSettings.GameDataPath)
	makeConfigPathAbs(&serverSettings.LegacyPHPPath)
	makeConfigPathAbs(&serverSettings.LegacyCGIBINPath)
	makeConfigPathAbs(&serverSettings.LegacyHTDOCSPath)
	makeConfigPathAbs(&serverSettings.PhpCgiPath)

	// Print out all path settings
	fmt.Println("Root Path:", serverSettings.RootPath)
	fmt.Println("Game Data Path:", serverSettings.GameDataPath)
	fmt.Println("Legacy PHP Path:", serverSettings.LegacyPHPPath)
	fmt.Println("Legacy CGI-BIN Path:", serverSettings.LegacyCGIBINPath)
	fmt.Println("Legacy HTDOCS Path:", serverSettings.LegacyHTDOCSPath)
	fmt.Println("PHP-CGI Path:", serverSettings.PhpCgiPath)
	fmt.Println("Htaccess Enabled:", serverSettings.EnableHtaccess)

	// Setup the proxy
	proxy = goproxy.NewProxyHttpServer()
	proxy.Verbose = serverSettings.VerboseLogging
	fmt.Println("Proxy Server started on port", serverSettings.ProxyPort)
	fmt.Println("Zip Server started on port", serverSettings.ServerHTTPPort)
}

func setContentType(r *http.Request, resp *http.Response) {
	if r == nil || resp == nil {
		return
	}

	currentMime := resp.Header.Get("Content-Type")
	fnameHeader := resp.Header.Get("ZIPSVR_FILENAME")
	fname := strings.TrimSpace(r.URL.Path)
	rext := strings.ToLower(filepath.Ext(fnameHeader))
	ext := strings.ToLower(filepath.Ext(fname))
	mime := ""

	if currentMime == "text/html; charset=utf-8" {
		currentMime = "text/html"
		resp.Header.Set("Content-Type", currentMime)
	}

	if (ext == ".php" || rext == ".php") && currentMime != "" {
		// Keep content types set by php script if available
		return
	}

	resp.Header.Del("Content-Type")

	// If the request already has an extension, fetch the mime via extension
	if ext != "" && len(ext) > 1 {
		e := ext[1:]
		mime = serverSettings.ExtMimeTypes[e]

		// Check if gzipped
		for _, element := range serverSettings.ExtGzippeddTypes {
			if element == e {
				resp.Header.Set("Content-Encoding", "gzip")
				break // String found, no need to continue iterating
			}
		}

		// Check if brotli compressed
		if e == "br" {
			resp.Header.Set("Content-Encoding", "br")
			// Try and use the previous ending for content type, if exists
			prevExt := filepath.Ext(strings.TrimSuffix(strings.ToLower(fname), "."+e))
			if prevExt != "" {
				prevMime := serverSettings.ExtMimeTypes[prevExt[1:]]
				if prevMime != "" {
					mime = prevMime
				}
			}
		}
	}

	// Sometimes we're given the filename via a header instead, check that too
	if mime == "" && rext != "" && len(rext) > 1 {
		e := rext[1:]
		mime = serverSettings.ExtMimeTypes[e]

		// Check if gzipped
		for _, element := range serverSettings.ExtGzippeddTypes {
			if element == e {
				resp.Header.Set("Content-Encoding", "gzip")
				break // String found, no need to continue iterating
			}
		}

		// Check if brotli compressed
		if e == "br" {
			resp.Header.Set("Content-Encoding", "br")
			// Try and use the previous ending for content type, if exists
			prevExt := filepath.Ext(strings.TrimSuffix(strings.ToLower(fnameHeader), "."+e))
			if prevExt != "" {
				prevMime := serverSettings.ExtMimeTypes[prevExt[1:]]
				if prevMime != "" {
					mime = prevMime
				}
			}
		}
	}

	// Set content type header
	if mime != "" {
		resp.Header.Del("Content-Type")
		resp.Header.Set("Content-Type", mime)
	}
}

func getProxyResp(r *http.Request, contents []byte) (*http.Response, error) {
	// Copy the original request
	gamezipRequest := &http.Request{
		Method: r.Method,
		URL: &url.URL{
			Scheme:   "http",
			Host:     "127.0.0.1:" + serverSettings.ServerHTTPPort,
			Path:     "content/" + r.URL.Host + r.URL.Path,
			RawQuery: r.URL.RawQuery,
		},
		Header: r.Header,
		Body:   nil,
	}
	gamezipRequest.Body = io.NopCloser(bytes.NewReader(contents))

	// Make the request to the zip server.
	client := &http.Client{
		// Don't follow redirects, let the client we've serving do it instead
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	proxyReq, err := http.NewRequest(gamezipRequest.Method, gamezipRequest.URL.String(), gamezipRequest.Body)
	if err != nil {
		fmt.Printf("UNHANDLED GAMEZIP ERROR: %s\n", err)
	}
	proxyReq.Header = gamezipRequest.Header

	proxyResp, err := client.Do(proxyReq)
	if err != nil {
		return nil, err
	}
	if proxyResp.StatusCode >= 500 {
		return proxyResp, nil
	}

	// Prevent htdocs loading
	// Intercept if we're serving /content/www.mochiads.com/static/lib/services/services.swf and it's smaller than 10kb (probably parked page)
	if r.URL.Host == "www.mochiads.com" && strings.HasPrefix(r.URL.Path, "/static/lib/services/services.swf") {
		resRecorder := httptest.NewRecorder()
		resRecorder.Header().Set("Content-Type", "text/html")
		resRecorder.Header().Set("Content-Length", strconv.Itoa(len(htmlContent)))
		resRecorder.Header().Set("ZIPSVR_FILENAME", "/empty.html")
		resRecorder.WriteHeader(http.StatusOK)
		resRecorder.Write([]byte(htmlContent))
		return resRecorder.Result(), nil
	}

	// Check Legacy
	if proxyResp.StatusCode >= 400 {
		// Copy the original request
		legacyRequest := &http.Request{
			Method: r.Method,
			URL: &url.URL{
				Scheme:   "http",
				Host:     r.URL.Host,
				Path:     r.URL.Path,
				RawQuery: r.URL.RawQuery,
			},
			Header: r.Header,
			Body:   nil,
		}
		// Copy in a new body reader
		legacyRequest.Body = io.NopCloser(bytes.NewReader(contents))

		// Choose which legacy method we're using
		if serverSettings.HandleLegacyRequests {
			// If internal, skip actual networking
			resRecorder := httptest.NewRecorder()
			ServeLegacy(resRecorder, legacyRequest)
			proxyResp = resRecorder.Result()
		} else {
			// Set the Proxy URL and apply it to the Transpor layer so that the request respects the proxy.
			proxyURL, _ := url.Parse("http://127.0.0.1:" + serverSettings.ExternalLegacyPort)
			proxy := http.ProxyURL(proxyURL)
			transport := &http.Transport{Proxy: proxy}

			// A custom Dialer is required for the "localflash" urls, instead of using the DNS, we use this.
			transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				//Set Dialer timeout and keepalive to 30 seconds and force the address to localhost.
				dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
				addr = "127.0.0.1:" + serverSettings.ExternalLegacyPort
				return dialer.DialContext(ctx, network, addr)
			}

			// Make the request with the custom transport
			client := &http.Client{Transport: transport, Timeout: 300 * time.Second}
			legacyResp, err := client.Do(legacyRequest)
			// An error occured, log it for debug purposes
			if err == nil {
				fmt.Printf("\tServing from External Legacy...\n")
				proxyResp = legacyResp
			} else {
				fmt.Printf("UNHANDLED EXTERNAL LEGACY ERROR: %s\n", err)
				return nil, err
			}
		}
	}

	return proxyResp, nil
}

func handleRequest(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
	// Remove port from host if exists (old apps don't clean it before sending requests?)
	r.URL.Host = strings.Split(r.URL.Host, ":")[0]
	r.Header.Del("If-Modified-Since")

	// Clone the body into both requests by reading and making 2 new readers
	contents, _ := io.ReadAll(r.Body)

	proxyResp, err := getProxyResp(r, contents)
	if err != nil {
		fmt.Printf("UNHANDLED GAMEZIP SERVER ERROR: %s\n", err)
		return r, nil
	}
	if proxyResp.StatusCode >= 500 {
		fmt.Println("Gamezip Server Error: ", proxyResp.StatusCode)
		return r, proxyResp
	}

	// Not found
	if proxyResp.StatusCode == 404 {
		// If it's a Brotli file request, check for an uncompressed file instead
		if strings.HasSuffix(r.URL.Path, ".br") {
			// Create a modified request with the path without .br extension
			unbrotliRequest := *r            // Create a copy of the original request
			unbrotliRequest.URL = &url.URL{} // Create a new URL to avoid modifying the original
			*unbrotliRequest.URL = *r.URL    // Copy all URL fields

			// Remove the .br extension from the path
			unbrotliRequest.URL.Path = strings.TrimSuffix(r.URL.Path, ".br")

			// Use the existing getProxyResp function to make the request
			unbrotliResp, err := getProxyResp(&unbrotliRequest, contents)
			if err != nil {
				fmt.Printf("Error requesting uncompressed file: %s\n", err)
				return r, proxyResp
			}

			// If we found the uncompressed version, use it
			if unbrotliResp.StatusCode == 200 {
				fmt.Printf("Found uncompressed version of %s\n", r.URL.Path)
				return r, unbrotliResp
			}

			// Close the response if we're not using it
			unbrotliResp.Body.Close()
		}
	}

	if proxyResp.StatusCode < 400 {
		setContentType(r, proxyResp)
	}

	fmt.Printf("Response: Status=%d, URL=%s\n",
		proxyResp.StatusCode,
		r.URL.String())

	// Check if content is brotli-encoded and decode it so we can respond to HTTP requests
	if proxyResp.StatusCode < 400 && strings.ToLower(proxyResp.Header.Get("Content-Encoding")) == "br" {
		// Read the brotli-encoded body
		brBody, err := io.ReadAll(proxyResp.Body)
		if err != nil {
			fmt.Printf("Error reading brotli-encoded body: %s\n", err)
		} else {
			// Close the original body
			proxyResp.Body.Close()

			// Decode the brotli content
			reader := brotli.NewReader(bytes.NewReader(brBody))
			decodedBody, err := io.ReadAll(reader)
			if err != nil {
				fmt.Printf("Error decoding brotli content: %s\n", err)
				// Restore original body if decoding fails
				proxyResp.Body = io.NopCloser(bytes.NewReader(brBody))
			} else {
				// Replace the body with decoded content
				proxyResp.Body = io.NopCloser(bytes.NewReader(decodedBody))
				// Remove the Content-Encoding header
				proxyResp.Header.Del("Content-Encoding")

				// Update Content-Length if it exists
				if proxyResp.ContentLength > 0 {
					proxyResp.ContentLength = int64(len(decodedBody))
					proxyResp.Header.Set("Content-Length", fmt.Sprintf("%d", len(decodedBody)))
				}

				fmt.Println("Decoded brotli content for HTTP request")
			}
		}
	}

	// Add extra headers
	proxyResp.Header.Set("Access-Control-Allow-Headers", "*")
	proxyResp.Header.Set("Access-Control-Allow-Methods", "*")
	proxyResp.Header.Set("Access-Control-Allow-Origin", "*")
	// Keep Alive
	if strings.ToLower(r.Header.Get("Connection")) == "keep-alive" {
		proxyResp.Header.Set("Connection", "Keep-Alive")
		proxyResp.Header.Set("Keep-Alive", "timeout=5; max=100")
	}

	return r, proxyResp
}

func main() {
	initServer()
	// To create CA cert, refer to https://wiki.mozilla.org/SecurityEngineering/x509Certs#Self_Signed_Certs
	// Replace CA in GoProxy
	certData := []byte(`-----BEGIN CERTIFICATE-----
MIICJDCCAcsCFFCWJV/hBHpY18k/14yUbDA6V/TTMAoGCCqGSM49BAMCMIGTMQsw
CQYDVQQGEwJVUzETMBEGA1UECAwKU29tZS1TdGF0ZTEoMCYGA1UECgwfRmxhc2hw
b2ludCBQcm94eSBVbnRydXN0ZWQgTUlUTTEoMCYGA1UECwwfRmxhc2hwb2ludCBQ
cm94eSBVbnRydXN0ZWQgTUlUTTEbMBkGA1UEAwwSZnBwcm94eS5sb2NhbC5zaXRl
MCAXDTIzMTAxNDEzNTQxNVoYDzIxMjMwOTIwMTM1NDE1WjCBkzELMAkGA1UEBhMC
VVMxEzARBgNVBAgMClNvbWUtU3RhdGUxKDAmBgNVBAoMH0ZsYXNocG9pbnQgUHJv
eHkgVW50cnVzdGVkIE1JVE0xKDAmBgNVBAsMH0ZsYXNocG9pbnQgUHJveHkgVW50
cnVzdGVkIE1JVE0xGzAZBgNVBAMMEmZwcHJveHkubG9jYWwuc2l0ZTBZMBMGByqG
SM49AgEGCCqGSM49AwEHA0IABDOkMb4Fb+waYfEXg5OszAyjNqcp8PLTqSC2fcfC
gX3Wqgvq4Vf46F4FViDKyo+E+6fOm3MauI3Vg2FGKUXf9jowCgYIKoZIzj0EAwID
RwAwRAIgHyjrkkCwuOQm5JO5SKeH3Om8dQm6m6a+1k5max2RqakCICQRzrm0ERo4
siAXSthMrOdDignP/cM10AcBe/J00Vw8
-----END CERTIFICATE-----`)
	keyData := []byte(`-----BEGIN EC PARAMETERS-----
BggqhkjOPQMBBw==
-----END EC PARAMETERS-----
-----BEGIN EC PRIVATE KEY-----
MHcCAQEEIGfj1mtowe1WiAMA3mK1VjgXV1lgUkliUxnk6lr5y/g5oAoGCCqGSM49
AwEHoUQDQgAEM6QxvgVv7Bph8ReDk6zMDKM2pynw8tOpILZ9x8KBfdaqC+rhV/jo
XgVWIMrKj4T7p86bcxq4jdWDYUYpRd/2Og==
-----END EC PRIVATE KEY-----`)

	cert, err := tls.X509KeyPair(certData, keyData)
	if err != nil {
		panic(err)
	}

	goproxy.MitmConnect.TLSConfig = goproxy.TLSConfigFromCA(&cert)

	// Handle HTTPS requests (DOES NOT HANDLE HTTP)
	if serverSettings.EnableHttpsProxy {
		proxy.OnRequest().HandleConnect(goproxy.AlwaysMitm)
	} else {
		proxy.OnRequest().HandleConnect(goproxy.AlwaysReject)
	}
	proxy.OnRequest().HijackConnect(func(req *http.Request, client net.Conn, ctx *goproxy.ProxyCtx) {
		_, resp := handleRequest(req, ctx)
		err := resp.Write(client)
		if err != nil {
			fmt.Printf("Error writing response to client: %s\n", err)
		}
		client.Close()
	})

	// Handle HTTP requests (DOES NOT HANDLE HTTPS)
	proxy.OnRequest().DoFunc(func(r *http.Request, ctx *goproxy.ProxyCtx) (*http.Request, *http.Response) {
		return handleRequest(r, ctx)
	})

	// Start ZIP server
	go func() {
		//TODO: Update these to be modifiable in the properties json.
		//TODO: Also update the "fpProxy/api/" to be in the properties json.
		log.Fatal(http.ListenAndServe("127.0.0.1:"+serverSettings.ServerHTTPPort,
			zipfs.EmptyFileServer(
				serverSettings.ApiPrefix,
				"",
				serverSettings.VerboseLogging,
				serverSettings.ExtIndexTypes,
				serverSettings.GameDataPath,
				serverSettings.PhpCgiPath,
				serverSettings.ExtMimeTypes,
				serverSettings.ExtScriptTypes,
				serverSettings.OverridePaths,
				serverSettings.LegacyHTDOCSPath,
				serverSettings.EnableHtaccess,
			),
		))
	}()

	// Start proxy server
	log.Fatal(http.ListenAndServe("127.0.0.1:"+serverSettings.ProxyPort, http.AllowQuerySemicolons(proxy)))
}
