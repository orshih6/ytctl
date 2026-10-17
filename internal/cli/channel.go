package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/spf13/cobra"
	"google.golang.org/api/youtube/v3"

	"github.com/orshih6/ytctl/internal/output"
	"github.com/orshih6/ytctl/internal/yt"
)

func newChannelCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "channel",
		Short: "Look up and edit channels",
	}

	cmd.AddCommand(
		&cobra.Command{
			Use:   "mine",
			Short: "Show the signed-in account's channel",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				client, err := newClient(cmd)
				if err != nil {
					return err
				}
				ch, err := client.MyChannel(cmd.Context())
				if err != nil {
					return err
				}
				return emit(cmd, ch, func(w io.Writer) error { return writeChannel(w, ch) })
			},
		},
		&cobra.Command{
			Use:   "get <channel-id>",
			Short: "Show a channel by ID",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				client, err := newClient(cmd)
				if err != nil {
					return err
				}
				ch, err := client.Channel(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return emit(cmd, ch, func(w io.Writer) error { return writeChannel(w, ch) })
			},
		},
		&cobra.Command{
			Use:   "find <@handle | username>",
			Short: "Find a channel by @handle or legacy username",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				client, err := newClient(cmd)
				if err != nil {
					return err
				}
				channels, err := client.FindChannels(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return emit(cmd, orEmpty(channels), func(w io.Writer) error {
					rows := make([][]string, 0, len(channels))
					for _, ch := range channels {
						row := []string{ch.Id, "", "", ""}
						if ch.Snippet != nil {
							row[1] = ch.Snippet.Title
						}
						if ch.Statistics != nil {
							row[2], row[3] = count(ch.Statistics.SubscriberCount), count(ch.Statistics.VideoCount)
						}
						rows = append(rows, row)
					}
					return output.Table(w, []string{"ID", "TITLE", "SUBSCRIBERS", "VIDEOS"}, rows)
				})
			},
		},
		newChannelUpdateCommand(),
		newChannelBannerCommand(),
	)
	return cmd
}

func newChannelUpdateCommand() *cobra.Command {
	var description, keywords, country, language string
	var madeForKids bool

	cmd := &cobra.Command{
		Use:   "update",
		Short: "Change the signed-in channel's description, keywords, country, language or audience",
		Long: "Change the signed-in account's channel. Only the flags you pass are changed.\n\n" +
			"The channel's name, handle and profile picture can only be changed in\n" +
			"YouTube Studio; the API does not offer them.",
		Example: "  ytctl channel update --description \"$(cat about.txt)\" --keywords 'science kids \"how it works\"'\n" +
			"  ytctl channel update --made-for-kids",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var patch yt.ChannelPatch
			flags := cmd.Flags()
			if flags.Changed("description") {
				patch.Description = &description
			}
			if flags.Changed("keywords") {
				patch.Keywords = &keywords
			}
			if flags.Changed("country") {
				patch.Country = &country
			}
			if flags.Changed("language") {
				patch.DefaultLanguage = &language
			}
			if flags.Changed("made-for-kids") {
				patch.MadeForKids = &madeForKids
			}
			if patch == (yt.ChannelPatch{}) {
				return errors.New("nothing to update: pass at least one of --description, --keywords, --country, --language, --made-for-kids")
			}
			client, err := newClient(cmd)
			if err != nil {
				return err
			}
			if _, err := client.UpdateMyChannel(cmd.Context(), patch); err != nil {
				return err
			}
			ch, err := client.MyChannel(cmd.Context())
			if err != nil {
				return err
			}
			return emit(cmd, ch, func(w io.Writer) error { return writeChannel(w, ch) })
		},
	}

	f := cmd.Flags()
	f.StringVar(&description, "description", "", "channel description (\"\" clears it)")
	f.StringVar(&keywords, "keywords", "", "space-separated keywords; quote a phrase to keep it together")
	f.StringVar(&country, "country", "", "country code, e.g. MN")
	f.StringVar(&language, "language", "", "default language of the channel's title and description, e.g. mn")
	f.BoolVar(&madeForKids, "made-for-kids", false, "declare the whole channel as made for kids (--made-for-kids=false undoes it)")
	return cmd
}

func newChannelBannerCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "banner <image>",
		Short: "Set the signed-in channel's banner",
		Long: "Upload a JPEG or PNG as the channel banner: 16:9, at least 2048×1152,\n" +
			"at most 6 MB. Keep text and logos in the middle 1235×338, the part\n" +
			"every device shows.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			file, err := os.Open(args[0])
			if err != nil {
				return err
			}
			defer file.Close()
			client, err := newClient(cmd)
			if err != nil {
				return err
			}
			url, err := client.UploadBanner(cmd.Context(), file)
			if err != nil {
				return fmt.Errorf("uploading the banner: %w", err)
			}
			ch, err := client.UpdateMyChannel(cmd.Context(), yt.ChannelPatch{BannerURL: &url})
			if err != nil {
				return fmt.Errorf("the banner was uploaded but not set: %w", err)
			}
			return emit(cmd, ch, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, "Banner set on", ch.Id)
				return err
			})
		},
	}
}

func writeChannel(w io.Writer, ch *youtube.Channel) error {
	fields := []output.Field{{Name: "ID", Value: ch.Id}}
	if s := ch.Snippet; s != nil {
		fields = append(fields,
			output.Field{Name: "Title", Value: s.Title},
			output.Field{Name: "Handle", Value: s.CustomUrl},
			output.Field{Name: "Created", Value: date(s.PublishedAt)},
			output.Field{Name: "Country", Value: s.Country},
		)
	}
	if st := ch.Statistics; st != nil {
		subscribers := count(st.SubscriberCount)
		if st.HiddenSubscriberCount {
			subscribers = "hidden"
		}
		fields = append(fields,
			output.Field{Name: "Subscribers", Value: subscribers},
			output.Field{Name: "Videos", Value: count(st.VideoCount)},
			output.Field{Name: "Views", Value: count(st.ViewCount)},
		)
	}
	if cd := ch.ContentDetails; cd != nil && cd.RelatedPlaylists != nil {
		fields = append(fields, output.Field{Name: "Uploads playlist", Value: cd.RelatedPlaylists.Uploads})
	}
	if b := ch.BrandingSettings; b != nil && b.Channel != nil && b.Channel.Keywords != "" {
		fields = append(fields, output.Field{Name: "Keywords", Value: b.Channel.Keywords})
	}
	if st := ch.Status; st != nil && st.MadeForKids {
		fields = append(fields, output.Field{Name: "Made for kids", Value: "yes"})
	}
	if s := ch.Snippet; s != nil {
		fields = append(fields, output.Field{Name: "Description", Value: s.Description})
	}
	return output.Fields(w, fields)
}

func count(n uint64) string { return strconv.FormatUint(n, 10) }

// date trims an RFC 3339 timestamp to its day.
func date(ts string) string {
	if len(ts) >= 10 {
		return ts[:10]
	}
	return ts
}

// orEmpty makes an empty result print as [] rather than null under --json.
func orEmpty[T any](items []T) []T {
	if items == nil {
		return []T{}
	}
	return items
}
