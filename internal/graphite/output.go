// Package graphite sends probe values to a Carbon plaintext listener.
package graphite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/rpinz/ashtray/internal/message"
	"github.com/rpinz/ashtray/internal/timeseries"
)

// Output describes a Graphite time-series output.
type Output struct {
	Address  string
	Prefix   string
	Filename string
	Field    string
	HTTPURL  string
}

// Series is the timing tuple and values returned by Graphite's raw renderer.
type Series = timeseries.Series

// Get retrieves a metric using Graphite's raw render endpoint.
func (o Output) Get(ctx context.Context, filename, from string) (Series, error) {
	base, err := url.Parse(o.HTTPURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return Series{}, fmt.Errorf("invalid Graphite HTTP URL %q", o.HTTPURL)
	}
	metric := strings.ReplaceAll(strings.ReplaceAll(filename, ".", "_"), "-", ".")
	if o.Prefix != "" {
		metric = o.Prefix + "." + metric
	}
	base.Path = strings.TrimRight(base.Path, "/") + "/render/"
	query := base.Query()
	query.Set("target", metric)
	query.Set("from", from)
	query.Set("format", "raw")
	base.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.String(), nil)
	if err != nil {
		return Series{}, err
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return Series{}, fmt.Errorf("Graphite render: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Series{}, fmt.Errorf("Graphite render: HTTP %s", resp.Status)
	}
	const maxResponse = 10 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return Series{}, fmt.Errorf("Graphite render: %w", err)
	}
	if len(data) > maxResponse {
		return Series{}, fmt.Errorf("Graphite render response is too large")
	}
	header, raw, ok := strings.Cut(strings.TrimSpace(string(data)), "|")
	parts := strings.Split(header, ",")
	if !ok || len(parts) != 4 {
		return Series{}, fmt.Errorf("invalid Graphite raw response")
	}
	var result Series
	times := []*int64{&result.From, &result.Until, &result.Step}
	for i, target := range times {
		*target, err = strconv.ParseInt(parts[i+1], 10, 64)
		if err != nil {
			return Series{}, fmt.Errorf("invalid Graphite timing: %w", err)
		}
	}
	for _, value := range strings.Split(raw, ",") {
		if value == "None" {
			result.Values = append(result.Values, math.NaN())
			continue
		}
		n, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return Series{}, fmt.Errorf("invalid Graphite value %q", value)
		}
		result.Values = append(result.Values, n)
	}
	return result, nil
}

// Emit sends each nonempty field value to Graphite.
func (o Output) Emit(msg message.Message) error {
	if o.Address == "" || o.Filename == "" || o.Field == "" {
		return fmt.Errorf("graphite requires an address, filename and field")
	}
	if math.IsNaN(msg.TS) || math.IsInf(msg.TS, 0) || msg.TS >= float64(math.MaxInt64) || msg.TS <= float64(math.MinInt64) {
		return fmt.Errorf("invalid graphite timestamp")
	}
	for _, row := range msg.Data {
		if row == nil || row[o.Field] == nil {
			continue
		}
		filename, err := timeseries.Filename(o.Filename, o.Field, msg, row)
		if err != nil {
			return err
		}
		metric := strings.ReplaceAll(strings.ReplaceAll(filename, ".", "_"), "-", ".")
		if o.Prefix != "" {
			metric = o.Prefix + "." + metric
		}
		if metric == "" || strings.IndexFunc(metric, unicode.IsSpace) >= 0 {
			return fmt.Errorf("invalid graphite metric %q", metric)
		}
		value, err := message.NumberOrBool(row[o.Field])
		if errors.Is(err, message.ErrNotNumeric) {
			return fmt.Errorf("graphite field %q is not numeric", o.Field)
		}
		if err != nil {
			return fmt.Errorf("graphite field %q is not finite", o.Field)
		}
		line := fmt.Sprintf("%s %s %d\n", metric, strconv.FormatFloat(value, 'g', -1, 64), int64(math.RoundToEven(msg.TS)))
		conn, err := net.DialTimeout("tcp", o.Address, 5*time.Second)
		if err != nil {
			return fmt.Errorf("graphite connection: %w", err)
		}
		if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			_ = conn.Close()
			return fmt.Errorf("graphite deadline: %w", err)
		}
		n, err := conn.Write([]byte(line))
		closeErr := conn.Close()
		if err != nil {
			return fmt.Errorf("graphite write: %w", err)
		}
		if n != len(line) {
			return fmt.Errorf("graphite write: short write")
		}
		if closeErr != nil {
			return fmt.Errorf("graphite close: %w", closeErr)
		}
	}
	return nil
}
