package scanner

import (
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"
)

const (
	kevURL            = "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json"
	epssURL           = "https://epss.empiricalsecurity.com/epss_scores-current.csv.gz"
	maxKEV            = 8 << 20
	maxEPSSCompressed = 16 << 20
	maxEPSSDecoded    = 64 << 20
)

var cveID = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,}$`)

type feedClient struct {
	client  *http.Client
	kevURL  string
	epssURL string
}

func publicFeeds() feedClient {
	return feedClient{&http.Client{Timeout: 15 * time.Second}, kevURL, epssURL}
}

func (f feedClient) get(ctx context.Context, url string, limit int64) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if req.URL.Scheme != "https" || req.URL.Host == "" || req.URL.User != nil {
		return nil, errors.New("feed requires HTTPS without user credentials")
	}
	req.Header.Set("Accept-Encoding", "identity")
	client := *f.client
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		// FIRST's current CSV redirects to its daily file on the same origin.
		if len(via) > 3 || next.URL.Scheme != "https" || next.URL.Host != req.URL.Host || next.URL.User != nil {
			return errors.New("feed redirect denied")
		}
		return nil
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("feed returned HTTP %d", res.StatusCode)
	}
	if res.ContentLength > limit {
		res.Body.Close()
		return nil, errors.New("feed exceeds download size limit")
	}
	return res.Body, nil
}

func (f feedClient) readKEV(ctx context.Context) ([]string, error) {
	body, err := f.get(ctx, f.kevURL, maxKEV)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	raw, err := io.ReadAll(io.LimitReader(body, maxKEV+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxKEV {
		return nil, errors.New("KEV feed exceeds size limit")
	}
	var feed struct {
		Vulnerabilities []struct {
			ID string `json:"cveID"`
		} `json:"vulnerabilities"`
	}
	if err := json.Unmarshal(raw, &feed); err != nil || feed.Vulnerabilities == nil {
		return nil, errors.New("invalid KEV catalog")
	}
	ids := make([]string, 0, len(feed.Vulnerabilities))
	for _, v := range feed.Vulnerabilities {
		if !cveID.MatchString(v.ID) {
			return nil, errors.New("invalid CVE identifier in KEV catalog")
		}
		ids = append(ids, v.ID)
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

func (f feedClient) readEPSS(ctx context.Context, wanted map[string]struct{}) (map[string]float64, error) {
	body, err := f.get(ctx, f.epssURL, maxEPSSCompressed)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	download := &io.LimitedReader{R: body, N: maxEPSSCompressed + 1}
	gz, err := gzip.NewReader(download)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	decoded := &io.LimitedReader{R: gz, N: maxEPSSDecoded + 1}
	csvReader := csv.NewReader(decoded)
	csvReader.Comment = '#'
	csvReader.ReuseRecord = true
	header, err := csvReader.Read()
	if err != nil || !slices.Equal(header, []string{"cve", "epss", "percentile"}) {
		return nil, errors.New("invalid EPSS CSV header")
	}
	scores := make(map[string]float64)
	for {
		row, err := csvReader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read EPSS CSV: %w", err)
		}
		if _, ok := wanted[row[0]]; !ok {
			continue
		}
		score, err := strconv.ParseFloat(row[1], 64)
		if err != nil || math.IsNaN(score) || score < 0 || score > 1 {
			return nil, errors.New("invalid EPSS score")
		}
		scores[row[0]] = score
	}
	if download.N == 0 || decoded.N == 0 {
		return nil, errors.New("EPSS feed exceeds size limit")
	}
	return scores, nil
}
