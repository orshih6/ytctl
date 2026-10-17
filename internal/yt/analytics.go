package yt

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/api/youtubeanalytics/v2"
)

// Report is an Analytics API result as plain rows: Columns names each
// value in a row, in order.
type Report struct {
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
}

// VideoMetrics are the per-video numbers that say whether a Short works:
// how many saw it, how much of it they watched, and what they did after.
var VideoMetrics = []string{
	"views", "averageViewDuration", "averageViewPercentage",
	"likes", "comments", "shares", "subscribersGained",
}

// VideoReport returns VideoMetrics per video on the signed-in channel
// between start and end (YYYY-MM-DD, inclusive), most viewed first.
func (c *Client) VideoReport(ctx context.Context, start, end string, limit int64) (*Report, error) {
	resp, err := c.analytics.Reports.Query().
		Ids("channel==MINE").
		StartDate(start).EndDate(end).
		Dimensions("video").
		Metrics(strings.Join(VideoMetrics, ",")).
		Sort("-views").
		MaxResults(limit).
		Context(ctx).Do()
	if err != nil {
		return nil, explain(err)
	}
	return toReport(resp.ColumnHeaders, resp.Rows), nil
}

// RetentionReport returns the audience retention curve of one video: for
// each point through the video (elapsedVideoTimeRatio, 0.01 to 1), the
// share of views still watching (audienceWatchRatio) and how that compares
// with similar videos (relativeRetentionPerformance, 0.5 is average).
func (c *Client) RetentionReport(ctx context.Context, videoID, start, end string) (*Report, error) {
	resp, err := c.analytics.Reports.Query().
		Ids("channel==MINE").
		StartDate(start).EndDate(end).
		Dimensions("elapsedVideoTimeRatio").
		Metrics("audienceWatchRatio,relativeRetentionPerformance").
		Filters("video==" + videoID).
		Context(ctx).Do()
	if err != nil {
		return nil, explain(err)
	}
	return toReport(resp.ColumnHeaders, resp.Rows), nil
}

// Query runs any Analytics report on the signed-in channel. sort and
// filters may be empty.
func (c *Client) Query(ctx context.Context, start, end, dimensions, metrics, sort, filters string, limit int64) (*Report, error) {
	call := c.analytics.Reports.Query().Ids("channel==MINE").StartDate(start).EndDate(end).Metrics(metrics)
	if dimensions != "" {
		call = call.Dimensions(dimensions)
	}
	if sort != "" {
		call = call.Sort(sort)
	}
	if filters != "" {
		call = call.Filters(filters)
	}
	if limit > 0 {
		call = call.MaxResults(limit)
	}
	resp, err := call.Context(ctx).Do()
	if err != nil {
		return nil, explain(err)
	}
	return toReport(resp.ColumnHeaders, resp.Rows), nil
}

func toReport(headers []*youtubeanalytics.ResultTableColumnHeader, rows [][]any) *Report {
	r := &Report{Rows: rows}
	for _, h := range headers {
		r.Columns = append(r.Columns, h.Name)
	}
	if r.Rows == nil {
		r.Rows = [][]any{}
	}
	return r
}

// Cell formats one report value: whole numbers without a fraction, the
// rest to one decimal place.
func Cell(v any) string {
	switch n := v.(type) {
	case float64:
		if n == float64(int64(n)) {
			return strconv.FormatInt(int64(n), 10)
		}
		return fmt.Sprintf("%.1f", n)
	case string:
		return n
	case nil:
		return ""
	default:
		return fmt.Sprint(n)
	}
}
