package yt

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/api/youtube/v3"
)

// PrivacyStatuses are the values YouTube accepts for a video's privacy.
var PrivacyStatuses = []string{"public", "unlisted", "private"}

// Draft is a video about to be uploaded: everything but the file.
type Draft struct {
	Title       string
	Description string
	Tags        []string
	Privacy     string
	Category    string
	PublishAt   string
	MadeForKids bool
	// SyntheticMedia discloses realistic altered or AI-generated content.
	SyntheticMedia bool
}

// Video validates the draft and turns it into the resource to insert. now
// is the time to judge PublishAt against.
func (opts Draft) Video(now time.Time) (*youtube.Video, error) {
	if err := CheckTitle(opts.Title); err != nil {
		return nil, err
	}
	if len(opts.Description) > 5000 {
		return nil, fmt.Errorf("the description is %d bytes; YouTube allows at most 5000", len(opts.Description))
	}
	if strings.ContainsAny(opts.Description, "<>") {
		return nil, errors.New("the description must not contain < or >")
	}
	if !slices.Contains(PrivacyStatuses, opts.Privacy) {
		return nil, fmt.Errorf("invalid --privacy %q: must be one of %s", opts.Privacy, strings.Join(PrivacyStatuses, ", "))
	}

	status := &youtube.VideoStatus{
		PrivacyStatus:           opts.Privacy,
		SelfDeclaredMadeForKids: opts.MadeForKids,
		ContainsSyntheticMedia:  opts.SyntheticMedia,
		// "Not made for kids" has to be said out loud, or YouTube leaves
		// the question open and asks it again in Studio.
		ForceSendFields: []string{"SelfDeclaredMadeForKids"},
	}
	if opts.PublishAt != "" {
		at, err := ParsePublishAt(opts.PublishAt, now)
		if err != nil {
			return nil, err
		}
		status.PublishAt = at.UTC().Format(time.RFC3339)
		status.PrivacyStatus = "private"
	}

	return &youtube.Video{
		Snippet: &youtube.VideoSnippet{
			Title:       opts.Title,
			Description: opts.Description,
			Tags:        opts.Tags,
			CategoryId:  opts.Category,
		},
		Status: status,
	}, nil
}

// ParsePublishAt reads a publish time, which must be a full
// timestamp later than now.
func ParsePublishAt(value string, now time.Time) (time.Time, error) {
	at, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid --publish-at %q: use a full timestamp with a UTC offset, like 2030-01-31T09:00:00+08:00", value)
	}
	if !at.After(now) {
		return time.Time{}, fmt.Errorf("invalid --publish-at %q: that time has already passed", value)
	}
	return at, nil
}

// CheckTitle enforces YouTube's limits on a title before a request (or a
// whole upload) is spent finding them out.
func CheckTitle(title string) error {
	switch {
	case strings.TrimSpace(title) == "":
		return errors.New("the title must not be empty")
	case len([]rune(title)) > 100:
		return fmt.Errorf("the title is %d characters; YouTube allows at most 100", len([]rune(title)))
	case strings.ContainsAny(title, "<>"):
		return errors.New("the title must not contain < or >")
	}
	return nil
}
