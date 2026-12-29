package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"

	"github.com/orshih6/ytctl/internal/auth"
	"github.com/orshih6/ytctl/internal/yt"
)

const token = "0123456789012345678901234567890123456789"

// google is a fake YouTube that records what reaches it.
type google struct {
	mu   sync.Mutex
	got  []string // "METHOD path"
	body bytes.Buffer
	fail int // status for uploads
}

func (g *google) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.got = append(g.got, r.Method+" "+r.URL.Path)
	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.HasPrefix(r.URL.Path, "/upload/") || strings.HasPrefix(r.URL.Path, "/resumable/"):
		g.body.Write(b)
		if g.fail != 0 {
			w.WriteHeader(g.fail)
			_, _ = io.WriteString(w, `{"error":{"code":400,"message":"bad video"}}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"newvid","snippet":{"title":"T"},"status":{"privacyStatus":"private"}}`)
	case r.URL.Path == "/youtube/v3/channels":
		_, _ = io.WriteString(w, `{"items":[{"id":"UC1","snippet":{"title":"Main"},"statistics":{"subscriberCount":"7"}}]}`)
	case r.URL.Path == "/youtube/v3/videos":
		_, _ = io.WriteString(w, `{"items":[{"id":"v1","snippet":{"title":"First"},"status":{"privacyStatus":"public"},"statistics":{"viewCount":"12"}}]}`)
	default:
		_, _ = io.WriteString(w, `{}`)
	}
}

func (g *google) count(prefix string) (n int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, r := range g.got {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func setup(t *testing.T) (*google, *httptest.Server, *mcp.ClientSession) {
	t.Helper()
	g := &google{}
	api := httptest.NewServer(g)
	t.Cleanup(api.Close)
	oldData, oldAn := dataAPI, analyticsAPI
	dataAPI, analyticsAPI = api.URL+"/", api.URL+"/"
	t.Cleanup(func() { dataAPI, analyticsAPI = oldData, oldAn })

	open := func() (*yt.Client, *http.Client, error) {
		c, err := yt.New(context.Background(), api.Client(), api.URL)
		return c, api.Client(), err
	}
	s := &Server{Accounts: []Account{{"main", open}, {"kids", open}}, Log: slog.New(slog.DiscardHandler), MaxUpload: 1 << 20}
	web := httptest.NewServer(s.Handler(token))
	t.Cleanup(web.Close)
	s.URL = web.URL

	c := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	sess, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: web.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return g, web, sess
}

type bearer struct{}

func (bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+token)
	return http.DefaultTransport.RoundTrip(r)
}

func call(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	r, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return err.Error(), true
	}
	return r.Content[0].(*mcp.TextContent).Text, r.IsError
}

func upload(at string) map[string]any {
	a := map[string]any{"channel": "main", "title": "T", "description": "D", "category": "24", "made_for_kids": false}
	if at != "" {
		a["publish_at"] = at
	}
	return a
}

var fileURL = regexp.MustCompile(`http://[^']+/files/[0-9a-f]+`)

func put(t *testing.T, url, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPut, url, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestTools(t *testing.T) {
	_, web, s := setup(t)
	tools, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools.Tools {
		if strings.Contains(tool.Name, "delete") || strings.Contains(tool.Name, "remove") {
			t.Errorf("%s: nothing here may delete", tool.Name)
		}
		b, _ := json.Marshal(tool.InputSchema)
		if tool.Name != "list_channels" && !strings.Contains(string(b), `"channel"`) {
			t.Errorf("%s has no channel argument: %s", tool.Name, b)
		}
	}
	if out, bad := call(t, s, "list_channels", nil); bad || !strings.Contains(out, "Main") || !strings.Contains(out, "kids") {
		t.Errorf("list_channels = %s", out)
	}
	if out, bad := call(t, s, "get_video", map[string]any{"channel": "main", "video_id": "v1"}); bad || !strings.Contains(out, `"views":12`) {
		t.Errorf("get_video = %s", out)
	}
	if out, bad := call(t, s, "get_video", map[string]any{"channel": "other", "video_id": "v1"}); !bad || !strings.Contains(out, "main, kids") {
		t.Errorf("an unknown channel = %s", out)
	}
	resp, err := http.Post(web.URL+"/mcp", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token: %d", resp.StatusCode)
	}
}

func TestUpload(t *testing.T) {
	g, _, s := setup(t)
	out, bad := call(t, s, "upload_video", upload(time.Now().Add(time.Hour).Format(time.RFC3339)))
	link := fileURL.FindString(out)
	if bad || link == "" || !strings.Contains(out, "Main") {
		t.Fatalf("upload_video = %s", out)
	}
	if g.count("POST /upload/") != 0 {
		t.Fatal("something was uploaded before the file came")
	}
	code, body := put(t, link, "the video")
	if code != http.StatusCreated || !strings.Contains(body, "newvid") {
		t.Fatalf("PUT = %d %s", code, body)
	}
	if !strings.Contains(g.body.String(), "the video") || !strings.Contains(g.body.String(), "publishAt") {
		t.Errorf("YouTube got %q", g.body.String())
	}
	if code, _ := put(t, link, "again"); code != http.StatusNotFound || g.count("POST /upload/") != 1 {
		t.Errorf("a link worked twice: %d", code)
	}
}

func TestUploadRefusals(t *testing.T) {
	g, _, s := setup(t)
	for name, change := range map[string]map[string]any{
		"past time":          {"publish_at": "2001-01-01T00:00:00Z"},
		"scheduled + public": {"publish_at": "2099-01-01T00:00:00Z", "privacy": "public"},
		"long title":         {"title": strings.Repeat("x", 101)},
		"no title":           {"title": " "},
		"bad privacy":        {"privacy": "hidden"},
	} {
		a := upload("")
		for k, v := range change {
			a[k] = v
		}
		if out, bad := call(t, s, "upload_video", a); !bad {
			t.Errorf("%s was accepted: %s", name, out)
		}
	}
	out, _ := call(t, s, "upload_video", upload(""))
	if code, _ := put(t, fileURL.FindString(out), strings.Repeat("x", 1<<20+1)); code != http.StatusRequestEntityTooLarge {
		t.Errorf("too big = %d", code)
	}
	out, _ = call(t, s, "upload_video", upload(""))
	if code, _ := put(t, fileURL.FindString(out), ""); code != http.StatusBadRequest {
		t.Errorf("empty = %d", code)
	}
	if g.count("POST /upload/") != 0 {
		t.Error("a refused file reached YouTube")
	}
	g.fail = 400
	out, _ = call(t, s, "upload_video", upload(""))
	if code, body := put(t, fileURL.FindString(out), "v"); code != http.StatusBadGateway || !strings.Contains(body, "nothing was uploaded") {
		t.Errorf("refused by YouTube = %d %s", code, body)
	}
}

func TestReadLink(t *testing.T) {
	g, _, s := setup(t)
	out, bad := call(t, s, "get_read_link", map[string]any{"channel": "main"})
	link := regexp.MustCompile(`http://[^']+/read/[0-9a-f]+`).FindString(out)
	if bad || link == "" {
		t.Fatalf("get_read_link = %s", out)
	}
	// ytctl itself, through the link.
	c, err := yt.New(context.Background(), http.DefaultClient, link+"/")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ch, err := c.MyChannel(ctx); err != nil || ch.Id != "UC1" {
		t.Errorf("MyChannel = %v, %v", ch, err)
	}
	if _, err := c.VideoReport(ctx, "2026-01-01", "2026-01-02", 5); err != nil || g.count("GET /v2/reports") != 1 {
		t.Errorf("VideoReport: %v", err)
	}
	before := len(g.got)
	if _, err := c.PostComment(ctx, "v1", "hi"); err == nil {
		t.Error("a comment went through a read link")
	}
	if err := c.DeleteVideo(ctx, "v1"); err == nil {
		t.Error("a delete went through a read link")
	}
	for _, p := range []string{"/youtube/v3/captions", "/youtube/v3/videos/../captions", "/oauth2/v1/tokeninfo", "/youtube/v3/videos/getRating"} {
		resp, err := http.Get(link + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Errorf("GET %s passed", p)
		}
	}
	if len(g.got) != before {
		t.Errorf("a refused call reached Google: %v", g.got[before:])
	}
}

func TestAccountsFollowTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	accounts, err := ParseAccounts(context.Background(), " main = "+path+" ; ", &oauth2.Config{})
	if err != nil || len(accounts) != 1 || accounts[0].Name != "main" {
		t.Fatalf("%v, %v", accounts, err)
	}
	if _, _, err := accounts[0].Open(); err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Errorf("no file: %v", err)
	}
	save := func(v string) {
		if err := auth.SaveToken(path, &oauth2.Token{AccessToken: v, RefreshToken: "r", Expiry: time.Now().Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	save("one")
	a, _, err := accounts[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	if b, _, _ := accounts[0].Open(); b != a {
		t.Error("the client was not kept")
	}
	save("two")
	if b, _, _ := accounts[0].Open(); b == a {
		t.Error("a new sign-in was not picked up")
	}
	before, _ := os.ReadFile(path)
	if !strings.Contains(string(before), "two") {
		t.Error("the token file was changed")
	}
	for _, spec := range []string{"", "main", "main=", "a=x;a=y"} {
		if _, err := ParseAccounts(context.Background(), spec, nil); err == nil {
			t.Errorf("%q was accepted", spec)
		}
	}
}
