package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sync"
	"time"
)

const (
	fileLinkTTL = 30 * time.Minute
	readLinkTTL = 3 * time.Hour
)

// links are random, short-lived URLs. A file link takes one file for one
// approved action; a read link lets ytctl read one channel for a while.
type links struct {
	mu    sync.Mutex
	files map[string]fileLink
	reads map[string]readLink
}

type fileLink struct {
	max     int64
	use     func(ctx context.Context, f io.Reader) (any, error)
	expires time.Time
}

type readLink struct {
	account Account
	expires time.Time
}

func newID() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (l *links) addFile(max int64, use func(context.Context, io.Reader) (any, error)) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.files == nil {
		l.files = map[string]fileLink{}
	}
	for k, v := range l.files {
		if time.Now().After(v.expires) {
			delete(l.files, k)
		}
	}
	id := newID()
	l.files[id] = fileLink{max, use, time.Now().Add(fileLinkTTL)}
	return id
}

// takeFile uses a file link up.
func (l *links) takeFile(id string) (fileLink, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k, ok := l.files[id]
	delete(l.files, id)
	return k, ok && time.Now().Before(k.expires)
}

func (l *links) addRead(a Account) (string, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.reads == nil {
		l.reads = map[string]readLink{}
	}
	for k, v := range l.reads {
		if time.Now().After(v.expires) {
			delete(l.reads, k)
		}
	}
	id, until := newID(), time.Now().Add(readLinkTTL)
	l.reads[id] = readLink{a, until}
	return id, until
}

func (l *links) read(id string) (Account, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k, ok := l.reads[id]
	return k.account, ok && time.Now().Before(k.expires)
}

const badLink = "this link is unknown, used or expired: ask for a new one"

// putFile receives the file for an approved upload. It is kept on disk
// first, so a client that goes away halfway leaves nothing on the channel.
func (s *Server) putFile(w http.ResponseWriter, r *http.Request) {
	l, ok := s.links.takeFile(r.PathValue("id"))
	if !ok {
		http.Error(w, badLink, http.StatusNotFound)
		return
	}
	s.uploading.Lock() // one file on disk at a time
	defer s.uploading.Unlock()
	f, err := os.CreateTemp("", "ytctl-*")
	if err != nil {
		http.Error(w, "no room for the file; nothing was sent to YouTube", http.StatusInternalServerError)
		return
	}
	defer os.Remove(f.Name())
	defer f.Close()
	n, err := io.Copy(f, http.MaxBytesReader(w, r.Body, l.max))
	if err == nil && n == 0 {
		err = errors.New("empty")
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			http.Error(w, "the file is too big; nothing was sent to YouTube", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "the file did not arrive whole; nothing was sent to YouTube", http.StatusBadRequest)
		return
	}
	// From here on it finishes even if the client stops waiting.
	res, err := l.use(context.WithoutCancel(r.Context()), f)
	s.Log.Info("file", "bytes", n, "ok", err == nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(res)
}

// readable is everything a read link opens: plain reads of the two APIs.
var readable = regexp.MustCompile(`^(youtube/v3/(channels|videos|search|playlists|playlistItems|commentThreads|videoCategories)|v2/reports)$`)

// Google's hosts; variables so tests can point them at a local server.
var (
	dataAPI      = "https://youtube.googleapis.com/"
	analyticsAPI = "https://youtubeanalytics.googleapis.com/"
)

// proxyRead passes one GET on to Google with the channel's credentials.
// Only the path and query go out, and only the status and body come back.
func (s *Server) proxyRead(w http.ResponseWriter, r *http.Request) {
	a, ok := s.links.read(r.PathValue("id"))
	if !ok {
		http.Error(w, badLink, http.StatusNotFound)
		return
	}
	path := r.PathValue("path")
	if !readable.MatchString(path) {
		http.Error(w, "a read link only reads videos, channels, playlists, comments and analytics", http.StatusForbidden)
		return
	}
	_, web, err := a.Open()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	base := dataAPI
	if path == "v2/reports" {
		base = analyticsAPI
	}
	q := r.URL.Query()
	q.Del("access_token")
	q.Del("key")
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, base+path+"?"+q.Encode(), nil)
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	resp, err := web.Do(req)
	if err != nil {
		// The URL in the error says nothing the caller doesn't know.
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
