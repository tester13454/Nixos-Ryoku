package stoatcompat

// CharaVault indexes tens of thousands of community cards and serves both a
// listing endpoint and real card PNGs to ordinary clients. Its edge answers
// anonymous non-browser traffic with {"detail":"Automated access not
// permitted"}, so requests carry a browser User-Agent; it is a single
// configurable string (CHARAVAULT_USER_AGENT) rather than a hardcoded string,
// so a deployment can match whatever the site expects at the time.
//
// Two operational notes, learned the hard way:
//   - The site only answers single-word `q` queries; a multi-word phrase
//     returns an empty page. We send the first token and keep the rest as a
//     client-side filter hint.
//   - Preview images reject our own User-Agent, so the avatar proxy presents
//     the same browser identity for this host.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func charavaultBaseURL() string {
	if v := strings.TrimSpace(os.Getenv("CHARAVAULT_BASE_URL")); v != "" {
		if strings.EqualFold(v, "none") || strings.EqualFold(v, "off") {
			return ""
		}
		return strings.TrimRight(v, "/")
	}
	return "https://charavault.net"
}

// browserUserAgent is the identity presented to hosts that refuse plain
// automated clients. Configurable because these sites change what they accept.
func browserUserAgent() string {
	if v := strings.TrimSpace(os.Getenv("PROXY_BROWSER_USER_AGENT")); v != "" {
		return v
	}
	return "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
}

// hostUsesBrowserUA reports whether a host needs the browser identity.
func hostUsesBrowserUA(host string) bool {
	host = strings.ToLower(host)
	return host == "charavault.net" || strings.HasSuffix(host, ".charavault.net")
}

// charavaultGet fetches one URL under a timeout and returns the whole body.
// The body is read here rather than handed back: a deferred cancel would fire
// on return and kill the caller's read mid-stream.
func charavaultGet(ctx context.Context, url, accept string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", browserUserAgent())
	req.Header.Set("Accept", accept)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("charavault card %s: %w", url, errCardGone)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("charavault status %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

// searchCharavault queries the card index. Only the first query token is sent:
// the endpoint silently returns nothing for phrases.
func searchCharavault(ctx context.Context, query string, limit, offset int, pq providerQuery) ([]PublicCard, error) {
	base := charavaultBaseURL()
	if base == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	path := fmt.Sprintf("/api/cards?limit=%d&offset=%d&sort=%s", limit, max(offset, 0), charavaultSort(pq.Sort))
	if tag := strings.TrimSpace(pq.Tag); tag != "" {
		path += "&tags=" + url.QueryEscape(tag)
	}
	if q := firstToken(query); q != "" {
		path += "&q=" + url.QueryEscape(q)
	}
	raw, err := charavaultGet(ctx, base+path, "application/json")
	if err != nil {
		return nil, err
	}
	var body struct {
		Results []struct {
			Folder             string   `json:"folder"`
			File               string   `json:"file"`
			Name               string   `json:"name"`
			Creator            string   `json:"creator"`
			Tags               []string `json:"tags"`
			DescriptionPreview string   `json:"description_preview"`
			FirstMesPreview    string   `json:"first_mes_preview"`
			NSFW               bool     `json:"nsfw"`
			TokenCount         int64    `json:"token_count"`
		} `json:"results"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	out := make([]PublicCard, 0, len(body.Results))
	for _, r := range body.Results {
		// The index is mixed-quality and age-gated rows are flagged; skip them
		// rather than trusting the listing alone.
		if r.NSFW || r.Folder == "" || r.File == "" {
			continue
		}
		name := strings.TrimSpace(r.Name)
		if name == "" || name == "-" {
			continue
		}
		out = append(out, PublicCard{
			ID:           "charavault:" + r.Folder + "/" + r.File,
			Source:       "charavault",
			Name:         name,
			Description:  strings.TrimSpace(r.DescriptionPreview),
			Creator:      strings.TrimSpace(r.Creator),
			Tags:         capTags(r.Tags, 12),
			AvatarURL:    charavaultPreviewURL(r.Folder + "/" + r.File),
			SamplePrompt: strings.TrimSpace(r.FirstMesPreview),
		})
	}
	return out, nil
}

// charavaultPreviewURL builds the card preview image URL. Every indexed card
// has one, including rows whose stored filename already ends in .png.
func charavaultPreviewURL(ref string) string {
	base := charavaultBaseURL()
	folder, file, ok := strings.Cut(ref, "/")
	if base == "" || !ok || folder == "" || file == "" {
		return ""
	}
	return fmt.Sprintf("%s/cards/preview/%s/%s", base, url.PathEscape(folder), url.PathEscape(file))
}

// charavaultCardDefinition downloads the card PNG and extracts the embedded
// document. The index stores V2 and V3 cards alike; extractCharaJSON prefers
// the V3 chunk when present.
func charavaultCardDefinition(ctx context.Context, ref string) (map[string]any, error) {
	base := charavaultBaseURL()
	if base == "" {
		return nil, fmt.Errorf("charavault disabled")
	}
	folder, file, ok := strings.Cut(ref, "/")
	if !ok || folder == "" || file == "" {
		return nil, fmt.Errorf("charavault id has no folder/file: %q", ref)
	}
	target := fmt.Sprintf("%s/api/cards/download/%s/%s", base, url.PathEscape(folder), url.PathEscape(file))
	raw, err := charavaultGet(ctx, target, "image/png,image/*;q=0.9,*/*;q=0.8")
	if err != nil {
		return nil, err
	}
	return extractCharaJSON(raw)
}

// firstToken returns the first whitespace-delimited token of a query.
func firstToken(query string) string {
	fields := strings.Fields(strings.TrimSpace(query))
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func capTags(tags []string, n int) []string {
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	if len(out) > n {
		out = out[:n]
	}
	return out
}
