package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/orshih6/ytctl/internal/auth"
	"github.com/orshih6/ytctl/internal/mcpserver"
)

func newMCPCommand() *cobra.Command {
	var (
		addr     string
		channels string
		maxMB    int64
	)
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Serve the Model Context Protocol, for use by an AI assistant",
		Long: "Serves your channels to an AI assistant: over stdin/stdout, or over HTTP with\n" +
			"--http. The assistant never sees a Google token, and no tool deletes anything.\n" +
			"Have your client ask you before each tool that changes a channel.\n\n" +
			"--channels (or YTCTL_MCP_CHANNELS) names the channels and their token files;\n" +
			"without it there is one, \"default\", from the usual sign-in.\n\n" +
			"With --http, YTCTL_MCP_TOKEN is the bearer token clients must send (32+\n" +
			"characters), and YTCTL_MCP_URL is where they reach the server, for its links.",
		Example: "  ytctl mcp\n" +
			"  ytctl mcp --http :8818 --channels \"main=/secrets/main.json; kids=/secrets/kids.json\"",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := configFrom(cmd)
			if err := cfg.RequireClient(); err != nil {
				return err
			}
			if channels == "" {
				channels = os.Getenv("YTCTL_MCP_CHANNELS")
			}
			if channels == "" {
				channels = "default=" + cfg.TokenPath
			}
			if maxMB < 1 {
				return errors.New("--max-upload-mb must be at least 1")
			}
			ctx := cmd.Context()
			accounts, err := mcpserver.ParseAccounts(ctx, channels, auth.NewConfig(cfg.ClientID, cfg.ClientSecret))
			if err != nil {
				return fmt.Errorf("--channels: %w", err)
			}
			s := &mcpserver.Server{Accounts: accounts, Version: buildVersion(), MaxUpload: maxMB << 20,
				Log: slog.New(slog.NewJSONHandler(cmd.ErrOrStderr(), nil))} // stdout belongs to MCP over stdio
			if addr == "" {
				return serveStdio(ctx, s)
			}
			token := os.Getenv("YTCTL_MCP_TOKEN")
			if len(token) < 32 {
				return errors.New("YTCTL_MCP_TOKEN must be set (32+ characters): clients send it as a bearer token")
			}
			ln, err := net.Listen("tcp", addr)
			if err != nil {
				return err
			}
			if s.URL = strings.TrimRight(os.Getenv("YTCTL_MCP_URL"), "/"); s.URL == "" {
				s.URL = "http://" + ln.Addr().String()
			}
			return serveHTTP(ctx, s, ln, s.Handler(token))
		},
	}
	cmd.Flags().StringVar(&addr, "http", "", "serve over HTTP on this address, e.g. :8818, instead of stdin/stdout")
	cmd.Flags().StringVar(&channels, "channels", "", "the channels to serve: \"name=token-file; name2=token-file2\"")
	cmd.Flags().Int64Var(&maxMB, "max-upload-mb", 1024, "biggest video to accept, in MB")
	return cmd
}

func serveHTTP(ctx context.Context, s *mcpserver.Server, ln net.Listener, h http.Handler) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		// Time for a running upload.
		stop, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_ = srv.Shutdown(stop)
	}()
	s.Log.Info("listening", "addr", ln.Addr().String(), "channels", len(s.Accounts), "version", s.Version)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-done
	return nil
}

// serveStdio serves MCP on stdin/stdout, and the links on a free local port.
func serveStdio(ctx context.Context, s *mcpserver.Server) error {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	s.URL = "http://" + ln.Addr().String()
	mux := http.NewServeMux()
	s.Links(mux)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	defer srv.Close()
	go func() { _ = srv.Serve(ln) }()
	return s.MCP().Run(ctx, &mcp.StdioTransport{})
}
