package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// jw.org's own search, the one its website uses. It is reached with an
// anonymous token that anyone may fetch without identifying themselves: no
// account, nothing of the owner's, nothing to keep secret.
//
// Why it is here at all: wol's HTML search needs EVERY word of the query to
// be in the document and matches whole words, so one misheard word empties
// the page. Measured on 2026-11-29, with the sentence the recognizer actually
// produced:
//
//	wol  "maqueta el si sale a predicar los domingos" -> 0 results
//	API  the same sentence -> "¿Qué tal si sale a predicar los domingos?" first
//
// The recognizer gets roughly one word in five wrong on this owner's Spanish,
// so a search that tolerates a wrong word is worth more than any ranking of
// ours. wol stays behind it as the fallback.
const (
	jwSearchAPI = "https://b.jw-cdn.org/apis/search/results"
	jwTokenURL  = "https://b.jw-cdn.org/tokens/jworg.jwt"
)

// jwTokenMargin asks for a new token slightly before the one in hand runs
// out, so a search is never spent discovering that it expired.
const jwTokenMargin = 2 * time.Minute

// jwAuth holds the anonymous token between searches. The token lives seven
// days, so fetching one per search would be a request nobody needs.
type jwAuth struct {
	mu    sync.Mutex
	token string
	exp   time.Time
	Now   func() time.Time
}

func (a *jwAuth) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// forget drops the token in hand. A search refused with 401 calls it, so the
// retry cannot repeat the same refused token.
func (a *jwAuth) forget() {
	a.mu.Lock()
	a.token, a.exp = "", time.Time{}
	a.mu.Unlock()
}

// held returns the token in hand when it is still good for a search.
func (a *jwAuth) held() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token == "" {
		return ""
	}
	if !a.exp.IsZero() && a.now().Add(jwTokenMargin).After(a.exp) {
		return ""
	}
	return a.token
}

func (a *jwAuth) keep(token string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.token = token
	a.exp, _ = jwTokenExpiry(token)
}

// jwTokenExpiry reads exp out of the token's payload. The signature is never
// verified: the token is public, we hold no key for it, and the only thing
// worth knowing is when to ask for another. Whatever comes back is used even
// when exp cannot be read, because a refused search tells us soon enough.
func jwTokenExpiry(token string) (time.Time, bool) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) < 2 {
		return time.Time{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}, false
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if json.Unmarshal(raw, &claims) != nil || claims.Exp == 0 {
		return time.Time{}, false
	}
	return time.Unix(claims.Exp, 0), true
}

// bearer returns a token to search with, fetching one when there is none or
// the one in hand has run out.
func (j *JW) bearer(ctx context.Context) (string, error) {
	if t := j.auth.held(); t != "" {
		return t, nil
	}
	where := j.TokenURL
	if where == "" {
		where = jwTokenURL
	}
	body, err := j.get(ctx, where)
	if err != nil {
		return "", fmt.Errorf("jw token: %w", err)
	}
	token := strings.TrimSpace(string(body))
	if token == "" {
		return "", fmt.Errorf("jw token: empty answer from %s", where)
	}
	j.auth.keep(token)
	return token, nil
}

// jwSearchResult is the part of the answer the bridge reads. The results
// arrive in groups, and a group can hold items of any kind: an article, a
// video, a song. Only what has a document behind it can be read out loud.
type jwSearchResult struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	Title   string `json:"title"`
	Context string `json:"context"`
	Lank    string `json:"lank"`
	// Links is raw on purpose: an item carries an object ({"wol": "..."}),
	// while the group around it carries an empty ARRAY. Decoding both into
	// one type failed against the live service even though a hand written
	// fixture passed (2026-11-29).
	Links   json.RawMessage  `json:"links"`
	Results []jwSearchResult `json:"results"`
}

// wolLink returns the wol link when this result carries one as an object.
func (r jwSearchResult) wolLink() string {
	if len(r.Links) == 0 {
		return ""
	}
	var links struct {
		WOL string `json:"wol"`
	}
	if json.Unmarshal(r.Links, &links) != nil {
		return ""
	}
	return links.WOL
}

// items flattens the groups, keeping the order the API ranked them in.
func (r jwSearchResult) items(out []jwSearchResult) []jwSearchResult {
	if r.Type == "item" {
		out = append(out, r)
	}
	for _, in := range r.Results {
		out = in.items(out)
	}
	return out
}

// jwDocOf reads the document number out of a result. The wol link carries it
// as docid=, and lank repeats it after a prefix ("pa-202011166"); either will
// do, and an item with neither cannot be read.
func jwDocOf(r jwSearchResult) int {
	if u, err := url.Parse(r.wolLink()); err == nil {
		if id := u.Query().Get("docid"); id != "" {
			if n, err := strconv.Atoi(id); err == nil {
				return n
			}
		}
	}
	if i := strings.LastIndex(r.Lank, "-"); i >= 0 {
		if n, err := strconv.Atoi(r.Lank[i+1:]); err == nil {
			return n
		}
	}
	return 0
}

// SearchJW asks jw.org's own search and returns what can be read, in the
// order it ranked them. A refused search is retried once with a new token,
// and only once: a service that keeps refusing us is not a loop to sit in.
func (j *JW) SearchJW(ctx context.Context, query string) ([]wolHit, error) {
	base := j.SearchAPI
	if base == "" {
		base = jwSearchAPI
	}
	ask := strings.TrimSpace(query)
	if ask == "" {
		return nil, fmt.Errorf("jw search: nothing to search for")
	}
	where := strings.TrimRight(base, "/") + "/S/all/?" +
		url.Values{"q": {ask}, "sort": {"rel"}}.Encode()
	var body []byte
	for try := 0; try < 2; try++ {
		token, err := j.bearer(ctx)
		if err != nil {
			return nil, err
		}
		b, status, err := j.getBearer(ctx, where, token)
		if err == nil {
			body = b
			break
		}
		if status != http.StatusUnauthorized || try == 1 {
			return nil, err
		}
		// The token was refused: drop it and ask for another, once.
		logf("jw search: token refused, asking for a new one")
		j.auth.forget()
	}
	var answer jwSearchResult
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, fmt.Errorf("jw search: %w", err)
	}
	var hits []wolHit
	for _, it := range answer.items(nil) {
		doc := jwDocOf(it)
		title := strings.TrimSpace(it.Title)
		if doc == 0 || title == "" {
			continue
		}
		hits = append(hits, wolHit{Title: title, Doc: doc, Ref: strings.TrimSpace(it.Context)})
	}
	return hits, nil
}

// getBearer is a GET that carries the token, and reports the status code so
// a refusal can be told apart from a network failure.
func (j *JW) getBearer(ctx context.Context, where, token string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", where, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux armv7l) puente/1.0")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := j.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil, resp.StatusCode, fmt.Errorf("jw search: HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return b, resp.StatusCode, err
}
