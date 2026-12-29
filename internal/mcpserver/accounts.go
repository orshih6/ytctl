package mcpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"strings"
	"sync"

	"golang.org/x/oauth2"

	"github.com/orshih6/ytctl/internal/auth"
	"github.com/orshih6/ytctl/internal/yt"
)

// Account is one signed-in channel, under the name the owner gave it.
type Account struct {
	Name string
	// Open returns the API client, and the HTTP client that carries the
	// account's credentials.
	Open func() (*yt.Client, *http.Client, error)
}

// ParseAccounts reads "name=token-file; name2=token-file2". The files are
// read when an account is used, and again whenever they change, so a new
// sign-in needs no restart.
func ParseAccounts(ctx context.Context, spec string, cfg *oauth2.Config) ([]Account, error) {
	var out []Account
	seen := map[string]bool{}
	for _, part := range strings.Split(spec, ";") {
		if strings.TrimSpace(part) == "" {
			continue
		}
		name, path, ok := strings.Cut(part, "=")
		name, path = strings.TrimSpace(name), strings.TrimSpace(path)
		if !ok || name == "" || path == "" {
			return nil, fmt.Errorf("%q is not name=token-file", strings.TrimSpace(part))
		}
		if seen[name] {
			return nil, fmt.Errorf("the channel name %q is used twice", name)
		}
		seen[name] = true
		out = append(out, Account{Name: name, Open: fromFile(ctx, cfg, path)})
	}
	if len(out) == 0 {
		return nil, errors.New("no channels")
	}
	return out, nil
}

func fromFile(ctx context.Context, cfg *oauth2.Config, path string) func() (*yt.Client, *http.Client, error) {
	var (
		mu     sync.Mutex
		raw    []byte
		client *yt.Client
		web    *http.Client
	)
	return func() (*yt.Client, *http.Client, error) {
		mu.Lock()
		defer mu.Unlock()
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, errors.New("this channel is not signed in: the owner has to sign in with `ytctl auth login`")
		}
		if err != nil {
			return nil, nil, errors.New("the stored sign-in can't be read")
		}
		if client != nil && bytes.Equal(data, raw) {
			return client, web, nil
		}
		tok, err := auth.LoadToken(path)
		if err != nil {
			return nil, nil, errors.New("the stored sign-in is damaged: the owner has to sign in again")
		}
		w := oauth2.NewClient(ctx, auth.ReadOnlySource(ctx, cfg, tok))
		c, err := yt.New(ctx, w, "")
		if err != nil {
			return nil, nil, err
		}
		raw, client, web = data, c, w
		return client, web, nil
	}
}
