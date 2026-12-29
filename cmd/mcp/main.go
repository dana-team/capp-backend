// Command capp-mcp exposes capp-backend's REST API as MCP (Model
// Context Protocol) tools over Streamable HTTP, for use by LLM agents.
package main

import (
	"context"
	"encoding/base64"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dana-team/capp-backend/internal/mcpserver"
	"github.com/dana-team/capp-backend/internal/mcpserver/oauth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// version is set at build time with -X main.version=<tag>; it becomes the
// version of the plugin capp-mcp serves.
var version = "dev"

func main() {
	var (
		port         int
		backendURL   string
		insecure     bool
		publicURL    string
		oauthKey     string
		redirectURIs string
		trustedProxy string
		writePlugin  string
	)
	flag.IntVar(&port, "port", envOrInt("CAPP_MCP_PORT", 8081), "port to listen on (env: CAPP_MCP_PORT)")
	flag.StringVar(&backendURL, "backend-url", envOr("CAPP_BACKEND_URL", "http://localhost:8080"), "capp-backend base URL (env: CAPP_BACKEND_URL)")
	flag.BoolVar(&insecure, "insecure", envOr("CAPP_MCP_INSECURE", "") == "true", "skip TLS certificate verification when calling capp-backend (env: CAPP_MCP_INSECURE=true)")
	flag.StringVar(&publicURL, "public-url", envOr("CAPP_MCP_PUBLIC_URL", ""), "external https base URL of this server; with --oauth-key, enables the OAuth login and GET /plugin.zip (env: CAPP_MCP_PUBLIC_URL)")
	flag.StringVar(&oauthKey, "oauth-key", envOr("CAPP_MCP_OAUTH_KEY", ""), "base64 32-byte key sealing OAuth state, the same on every replica; enables the OAuth login (env: CAPP_MCP_OAUTH_KEY)")
	flag.StringVar(&redirectURIs, "oauth-redirect-uris", envOr("CAPP_MCP_OAUTH_REDIRECT_URIS", strings.Join(oauth.DefaultRedirectURIs, ",")), "comma-separated https or app-scheme (claude://...) redirect URIs OAuth clients may register, replacing the defaults; loopback http is always allowed (env: CAPP_MCP_OAUTH_REDIRECT_URIS)")
	flag.StringVar(&trustedProxy, "trusted-proxies", envOr("CAPP_MCP_TRUSTED_PROXIES", ""), "comma-separated CIDRs of the proxies in front of capp-mcp (router, Knative activator) whose X-Forwarded-For entries name the user for the backend's login rate limit; loopback is always trusted (env: CAPP_MCP_TRUSTED_PROXIES)")
	flag.StringVar(&writePlugin, "write-plugin", "", "write the Claude plugin zip for --public-url to this path and exit; the server at that URL needs the OAuth login (--oauth-key) for the plugin to sign in")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if writePlugin != "" {
		if err := writePluginFile(writePlugin, publicURL); err != nil {
			fmt.Fprintln(os.Stderr, "capp-mcp:", err)
			os.Exit(1)
		}
		return
	}

	addr := fmt.Sprintf(":%d", port)

	mcpServer := mcpserver.NewServer(mcpserver.Config{
		Backend: mcpserver.Backend{BaseURL: backendURL, Insecure: insecure},
	})

	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return mcpServer
	}, &mcp.StreamableHTTPOptions{
		Logger: logger,
		// Stateless mode: each request is independently authenticated and proxied
		// to capp-backend. Enables scale-to-zero and horizontal scaling without
		// sticky routing.
		Stateless: true,
		// A same-pod sidecar forwards via 127.0.0.1 but preserves the external
		// Host header, so disable the SDK's loopback protection. Tool calls still
		// require a bearer token validated by capp-backend.
		DisableLocalhostProtection: true,
	})

	mux := http.NewServeMux()
	mcpHandler := mcpserver.AuthMiddleware(streamable)
	if oauthKey != "" {
		key, err := base64.StdEncoding.DecodeString(oauthKey)
		if err != nil {
			logger.Error("--oauth-key is not valid base64")
			os.Exit(1)
		}
		authServer, err := oauth.New(oauth.Config{
			PublicURL:      publicURL,
			Key:            key,
			RedirectURIs:   splitList(redirectURIs),
			BackendURL:     backendURL,
			Insecure:       insecure,
			TrustedProxies: splitList(trustedProxy),
			Logger:         logger,
		})
		if err != nil {
			logger.Error("invalid OAuth configuration", "error", err)
			os.Exit(1)
		}
		authServer.Register(mux)
		// Without a valid token /mcp answers 401 with the challenge that
		// starts the login; with one it behaves as before.
		mcpHandler = authServer.RequireToken(mcpHandler)
	}
	mux.Handle("/mcp", mcpHandler)
	if err := servePlugin(mux, publicURL, oauthKey != "", logger); err != nil {
		logger.Error("building the plugin", "error", err)
		os.Exit(1)
	}
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		logger.Info("capp-mcp starting", "port", port, "backendURL", backendURL, "version", version,
			"publicURL", publicURL, "oauth", oauthKey != "")
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server failed", "error", err)
			os.Exit(1)
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	<-ctx.Done()

	logger.Info("capp-mcp shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envOrInt(key string, def int) int {
	v, ok := os.LookupEnv(key)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

func splitList(s string) []string {
	var out []string
	for part := range strings.SplitSeq(s, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

// servePlugin mounts GET /plugin.zip when capp-mcp has a public URL and the
// OAuth login. The plugin carries no token and relies on the login's 401
// challenge on /mcp, so without --oauth-key a user could install it and never
// be able to sign in; the route stays off then, with a warning.
func servePlugin(mux *http.ServeMux, publicURL string, oauthOn bool, logger *slog.Logger) error {
	if publicURL == "" {
		return nil
	}
	if !oauthOn {
		logger.Warn("GET /plugin.zip is off: the Claude plugin signs users in through the OAuth login, which needs --oauth-key")
		return nil
	}
	plugin, err := mcpserver.PluginHandler(publicURL, version)
	if err != nil {
		return err
	}
	mux.Handle("GET /plugin.zip", plugin)
	return nil
}

// writePluginFile writes the plugin zip, for an administrator who hands it
// out instead of linking to /plugin.zip.
func writePluginFile(path, publicURL string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := mcpserver.BuildPlugin(f, publicURL, version); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
