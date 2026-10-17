package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/orshih6/ytctl/internal/output"
	"github.com/orshih6/ytctl/internal/yt"
)

func newAnalyticsCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "analytics",
		Short: "Read the signed-in channel's YouTube Analytics",
		Long: "Read YouTube Analytics for the signed-in channel. Analytics lag by about\n" +
			"two days, so the newest videos show little or nothing yet.\n\n" +
			"A sign-in from before analytics existed in ytctl lacks the permission;\n" +
			"run `ytctl auth login` again.",
	}
	cmd.AddCommand(newAnalyticsVideosCommand(), newAnalyticsRetentionCommand(), newAnalyticsQueryCommand())
	return cmd
}

// dateRange turns --days into the inclusive start and end dates the API
// wants, ending today.
func dateRange(days int, now time.Time) (string, string, error) {
	if days < 1 {
		return "", "", errors.New("--days must be at least 1")
	}
	end := now.UTC()
	return end.AddDate(0, 0, -(days - 1)).Format("2006-01-02"), end.Format("2006-01-02"), nil
}

func newAnalyticsVideosCommand() *cobra.Command {
	var days int
	var limit int64
	cmd := &cobra.Command{
		Use:   "videos",
		Short: "Views, watch percentage, likes, comments, shares and subscribers per video",
		Long: "Per-video numbers for the last --days days, most viewed first.\n\n" +
			"AVG % is averageViewPercentage: how much of the video an average view\n" +
			"watched. For a Short it can pass 100 when people watch it more than once.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			start, end, err := dateRange(days, time.Now())
			if err != nil {
				return err
			}
			client, err := newClient(cmd)
			if err != nil {
				return err
			}
			report, err := client.VideoReport(cmd.Context(), start, end, limit)
			if err != nil {
				return err
			}
			return emit(cmd, report, func(w io.Writer) error {
				ids := make([]string, 0, len(report.Rows))
				for _, row := range report.Rows {
					ids = append(ids, yt.Cell(row[0]))
				}
				titles := map[string]string{}
				if len(ids) > 0 {
					videos, err := client.Videos(cmd.Context(), ids)
					if err != nil {
						return err
					}
					for _, v := range videos {
						titles[v.Id] = v.Snippet.Title
					}
				}
				rows := make([][]string, 0, len(report.Rows))
				for _, row := range report.Rows {
					cells := make([]string, 0, len(row)+1)
					for _, v := range row {
						cells = append(cells, yt.Cell(v))
					}
					cells = append(cells, output.Truncate(titles[cells[0]], 60))
					rows = append(rows, cells)
				}
				fmt.Fprintf(w, "%s to %s\n", start, end)
				return output.Table(w, []string{"VIDEO", "VIEWS", "AVG SECS", "AVG %", "LIKES", "COMMENTS", "SHARES", "SUBS", "TITLE"}, rows)
			})
		},
	}
	cmd.Flags().IntVar(&days, "days", 28, "how many days back, ending today")
	cmd.Flags().Int64Var(&limit, "limit", 50, "number of videos, 1-200")
	return cmd
}

func newAnalyticsRetentionCommand() *cobra.Command {
	var days int
	cmd := &cobra.Command{
		Use:   "retention <video-id>",
		Short: "Where viewers stop watching one video",
		Long: "The audience retention curve of one video over the last --days days.\n\n" +
			"WATCHING is the share of views still watching at that point of the video\n" +
			"(above 1 means parts were rewatched). VS SIMILAR compares that with\n" +
			"similar videos: 0.5 is average, higher is better.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			start, end, err := dateRange(days, time.Now())
			if err != nil {
				return err
			}
			client, err := newClient(cmd)
			if err != nil {
				return err
			}
			report, err := client.RetentionReport(cmd.Context(), args[0], start, end)
			if err != nil {
				return err
			}
			return emit(cmd, report, func(w io.Writer) error {
				if len(report.Rows) == 0 {
					_, err := fmt.Fprintln(w, "No retention data yet: YouTube needs some views and about two days.")
					return err
				}
				rows := make([][]string, 0, len(report.Rows))
				for _, row := range report.Rows {
					at, _ := row[0].(float64)
					watching, _ := row[1].(float64)
					rows = append(rows, []string{
						fmt.Sprintf("%3.0f%%", at*100),
						fmt.Sprintf("%.2f", watching),
						yt.Cell(row[2]),
						strings.Repeat("█", int(watching*40+0.5)),
					})
				}
				return output.Table(w, []string{"AT", "WATCHING", "VS SIMILAR", ""}, rows)
			})
		},
	}
	cmd.Flags().IntVar(&days, "days", 28, "how many days back, ending today")
	return cmd
}

func newAnalyticsQueryCommand() *cobra.Command {
	var days int
	var limit int64
	var dimensions, metrics, sort, filters string
	cmd := &cobra.Command{
		Use:   "query",
		Short: "Run any YouTube Analytics report",
		Long: "Run a report with the dimensions and metrics you name; see\n" +
			"https://developers.google.com/youtube/analytics/dimsmets/dims for the list.",
		Example: "  ytctl analytics query --dimensions insightTrafficSourceType --metrics views --sort -views\n" +
			"  ytctl analytics query --dimensions country --metrics views,averageViewPercentage --sort -views --limit 10\n" +
			"  ytctl analytics query --dimensions ageGroup,gender --metrics viewerPercentage",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			start, end, err := dateRange(days, time.Now())
			if err != nil {
				return err
			}
			client, err := newClient(cmd)
			if err != nil {
				return err
			}
			report, err := client.Query(cmd.Context(), start, end, dimensions, metrics, sort, filters, limit)
			if err != nil {
				return err
			}
			return emit(cmd, report, func(w io.Writer) error {
				rows := make([][]string, 0, len(report.Rows))
				for _, row := range report.Rows {
					cells := make([]string, 0, len(row))
					for _, v := range row {
						cells = append(cells, yt.Cell(v))
					}
					rows = append(rows, cells)
				}
				headers := make([]string, len(report.Columns))
				for i, c := range report.Columns {
					headers[i] = strings.ToUpper(c)
				}
				return output.Table(w, headers, rows)
			})
		},
	}
	f := cmd.Flags()
	f.IntVar(&days, "days", 28, "how many days back, ending today")
	f.StringVar(&dimensions, "dimensions", "", "comma-separated dimensions, e.g. country")
	f.StringVar(&metrics, "metrics", "views", "comma-separated metrics")
	f.StringVar(&sort, "sort", "", "sort by a metric; prefix - for descending")
	f.StringVar(&filters, "filters", "", "e.g. video==ID or country==US")
	f.Int64Var(&limit, "limit", 0, "maximum rows (some dimensions require one)")
	return cmd
}
