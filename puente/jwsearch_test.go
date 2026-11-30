package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// jwAPIBody is the shape jw.org's own search returns, kept from a real
// response measured on 2026-11-29 for the query the recognizer mangled
// ("maqueta el si sale a predicar los domingos"). The third item is a song:
// it carries no document, so nothing can be read from it.
const jwAPIBody = `{
  "results": [
    {"type": "group", "links": [], "results": [
      {"type": "item", "subtype": "article",
       "links": {"wol": "https://wol.jw.org/wol/finder?wtlocale=S&docid=202011166&p=doc"},
       "lank": "pa-202011166",
       "context": "Nuestro Ministerio del Reino 2011",
       "title": "¿Qué tal si sale a predicar los domingos?",
       "insight": {"rank": 1}},
      {"type": "item", "subtype": "article",
       "links": {"wol": "https://wol.jw.org/wol/finder?wtlocale=S&docid=102024007&p=doc"},
       "lank": "pa-102024007",
       "context": "¡DESPERTAD!",
       "title": "¿Qué está pasando con el respeto?",
       "insight": {"rank": 2}},
      {"type": "item", "subtype": "song",
       "links": [],
       "title": "Listo para predicar",
       "insight": {"rank": 3}}
    ]}
  ],
  "insight": {"query": "maqueta el si sale a predicar los domingos", "total": {"value": 10000}}
}`

// jwt builds an unsigned token whose payload carries exp, which is all the
// bridge reads: it never verifies the signature, because the token is a
// public one anyone may fetch and the only question is when to ask for
// another.
func jwt(exp time.Time) string {
	payload, _ := json.Marshal(map[string]any{"exp": exp.Unix(), "iss": "jworg:auth:prd"})
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc(payload) + ".firma"
}

// jwAPIServer is a stand-in for b.jw-cdn.org: it hands out a token and
// answers searches, counting both so a test can prove the token is fetched
// once and renewed only when it has to be.
type jwAPIServer struct {
	mu       sync.Mutex
	tokens   int           // how many times the token was fetched
	searches int           // how many searches arrived
	seen     []string      // the Authorization header of each search
	fail401  int           // answer this many searches with 401 first
	exp      time.Duration // how long the token it hands out is valid
	body     string
	srv      *httptest.Server
}

func newJWAPIServer(t *testing.T) *jwAPIServer {
	t.Helper()
	s := &jwAPIServer{exp: 7 * 24 * time.Hour, body: jwAPIBody}
	mux := http.NewServeMux()
	mux.HandleFunc("/tokens/jworg.jwt", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.tokens++
		n := s.tokens
		exp := s.exp
		s.mu.Unlock()
		fmt.Fprint(w, jwt(time.Now().Add(exp))+fmt.Sprintf("#%d", n))
	})
	mux.HandleFunc("/apis/search/results/", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.searches++
		s.seen = append(s.seen, r.Header.Get("Authorization"))
		left := s.fail401
		if left > 0 {
			s.fail401--
		}
		body := s.body
		s.mu.Unlock()
		if left > 0 {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `[{"title":"Token validation error","status":401}]`)
			return
		}
		fmt.Fprint(w, body)
	})
	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.srv.Close)
	return s
}

func (s *jwAPIServer) client() *JW {
	return &JW{
		HTTP:      s.srv.Client(),
		WOLBase:   s.srv.URL,
		SearchAPI: s.srv.URL + "/apis/search/results",
		TokenURL:  s.srv.URL + "/tokens/jworg.jwt",
	}
}

func (s *jwAPIServer) counts() (tokens, searches int, auth []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokens, s.searches, append([]string(nil), s.seen...)
}

// TestJWSearchKeepsTheOrderTheAPIRanked covers the reason for using it at all:
// jw.org ranks by relevance, so the first result is the answer and the bridge
// must not reorder it away.
func TestJWSearchKeepsTheOrderTheAPIRanked(t *testing.T) {
	s := newJWAPIServer(t)
	hits, err := s.client().SearchJW(context.Background(), "maqueta el si sale a predicar los domingos")
	if err != nil {
		t.Fatalf("SearchJW: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("got %d hits, want 2 (the song has no document): %+v", len(hits), hits)
	}
	if hits[0].Doc != 202011166 || !strings.Contains(hits[0].Title, "predicar los domingos") {
		t.Errorf("first hit = %+v, want doc 202011166 and the title it ranked first", hits[0])
	}
	if !strings.Contains(hits[0].Ref, "Ministerio del Reino") {
		t.Errorf("first hit Ref = %q, want the publication the API named", hits[0].Ref)
	}
	if hits[1].Doc != 102024007 {
		t.Errorf("second hit = %+v, want doc 102024007", hits[1])
	}
}

// TestJWSearchSkipsWhatCannotBeRead pins the item the fixture holds on
// purpose: a song with no document behind it. Reading is the whole point, so
// an entry with no docid is not a candidate.
func TestJWSearchSkipsWhatCannotBeRead(t *testing.T) {
	s := newJWAPIServer(t)
	hits, err := s.client().SearchJW(context.Background(), "predicar")
	if err != nil {
		t.Fatalf("SearchJW: %v", err)
	}
	for _, h := range hits {
		if h.Doc == 0 {
			t.Errorf("kept a hit with no document: %+v", h)
		}
	}
}

// TestTheTokenIsFetchedOnceAndKept covers the cost side: the token lives
// seven days, so asking for one per search would be a request nobody needs.
func TestTheTokenIsFetchedOnceAndKept(t *testing.T) {
	s := newJWAPIServer(t)
	j := s.client()
	for i := 0; i < 3; i++ {
		if _, err := j.SearchJW(context.Background(), "predicar"); err != nil {
			t.Fatalf("search %d: %v", i, err)
		}
	}
	tokens, searches, auth := s.counts()
	if tokens != 1 {
		t.Errorf("fetched the token %d times, want 1", tokens)
	}
	if searches != 3 {
		t.Errorf("made %d searches, want 3", searches)
	}
	for i, a := range auth {
		if !strings.HasPrefix(a, "Bearer ") {
			t.Errorf("search %d sent Authorization %q, want a Bearer token", i, a)
		}
	}
}

// TestA401AsksForANewTokenAndSearchesAgain is the whole answer to the seven
// day life of the token: nothing has to be stored or renewed on a timer,
// because the only moment it matters is when a search is refused.
func TestA401AsksForANewTokenAndSearchesAgain(t *testing.T) {
	s := newJWAPIServer(t)
	s.fail401 = 1
	j := s.client()
	hits, err := j.SearchJW(context.Background(), "predicar")
	if err != nil {
		t.Fatalf("SearchJW after a 401: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("the retry brought nothing back")
	}
	tokens, searches, auth := s.counts()
	if tokens != 2 {
		t.Errorf("fetched the token %d times, want 2 (one, then one after the 401)", tokens)
	}
	if searches != 2 {
		t.Errorf("made %d searches, want 2 (the refused one and the retry)", searches)
	}
	if len(auth) == 2 && auth[0] == auth[1] {
		t.Error("retried with the same token; the refused one must be dropped")
	}
}

// TestA401TwiceGivesUp keeps the retry from becoming a loop against a service
// that is simply refusing us.
func TestA401TwiceGivesUp(t *testing.T) {
	s := newJWAPIServer(t)
	s.fail401 = 5
	if _, err := s.client().SearchJW(context.Background(), "predicar"); err == nil {
		t.Fatal("SearchJW returned no error while every search was refused")
	}
	_, searches, _ := s.counts()
	if searches > 2 {
		t.Errorf("made %d searches, want at most 2: one try and one retry", searches)
	}
}

// TestAnExpiredTokenIsReplacedBeforeItIsUsed covers the cheap half: when the
// token the bridge holds is already past its life, there is no reason to
// spend a search finding out.
func TestAnExpiredTokenIsReplacedBeforeItIsUsed(t *testing.T) {
	s := newJWAPIServer(t)
	s.exp = -time.Hour // every token it hands out is already expired
	j := s.client()
	if _, err := j.SearchJW(context.Background(), "predicar"); err != nil {
		t.Fatalf("SearchJW: %v", err)
	}
	if _, err := j.SearchJW(context.Background(), "predicar"); err != nil {
		t.Fatalf("second SearchJW: %v", err)
	}
	tokens, _, _ := s.counts()
	if tokens != 2 {
		t.Errorf("fetched the token %d times, want 2: an expired one is never reused", tokens)
	}
}

// TestTheTokenExpiryIsReadWithoutVerifyingIt documents what the bridge does
// and does not do with the token: it reads exp to know when to ask again, and
// never pretends to validate a signature it has no key for.
func TestTheTokenExpiryIsReadWithoutVerifyingIt(t *testing.T) {
	want := time.Now().Add(72 * time.Hour).Truncate(time.Second)
	got, ok := jwTokenExpiry(jwt(want))
	if !ok {
		t.Fatal("jwTokenExpiry could not read exp from a well formed token")
	}
	if !got.Equal(want) {
		t.Errorf("exp = %v, want %v", got, want)
	}
	for _, bad := range []string{"", "no-es-un-token", "a.b", "a.!!!.c"} {
		if _, ok := jwTokenExpiry(bad); ok {
			t.Errorf("jwTokenExpiry(%q) claimed to read an expiry", bad)
		}
	}
}

// TestFindCandidatesFallsBackToWOL keeps the search working when jw.org's API
// is unreachable, refusing us, or simply has nothing: the wol ladder with its
// wildcard step stays behind it.
func TestFindCandidatesFallsBackToWOL(t *testing.T) {
	fixture, err := os.ReadFile("testdata/wol-search-domingos.html")
	if err != nil {
		t.Skipf("no wol search fixture to fall back to: %v", err)
	}
	s := newJWAPIServer(t)
	s.body = `{"results": []}` // the API answers, with nothing in it
	mux := http.NewServeMux()
	mux.HandleFunc("/es/wol/s/r4/lp-s", func(w http.ResponseWriter, r *http.Request) {
		w.Write(fixture)
	})
	wol := httptest.NewServer(mux)
	t.Cleanup(wol.Close)
	j := s.client()
	j.WOLBase = wol.URL
	hits, err := j.FindCandidates(context.Background(), "que tal si sale a predicar los domingos", "", "")
	if err != nil {
		t.Fatalf("FindCandidates did not fall back to wol: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("the wol fallback brought nothing back")
	}
	// The point of the test: the API was asked FIRST, and wol answered only
	// because it had nothing.
	_, searches, _ := s.counts()
	if searches != 1 {
		t.Errorf("the API was asked %d times, want exactly 1 before falling back", searches)
	}
}

// TestNoAPIConfiguredUsesOnlyWOL keeps the API optional: the flag that empties
// it must leave the bridge on wol alone, with no request to jw.org at all.
func TestNoAPIConfiguredUsesOnlyWOL(t *testing.T) {
	fixture, err := os.ReadFile("testdata/wol-search-domingos.html")
	if err != nil {
		t.Skipf("no wol search fixture: %v", err)
	}
	s := newJWAPIServer(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/es/wol/s/r4/lp-s", func(w http.ResponseWriter, r *http.Request) {
		w.Write(fixture)
	})
	wol := httptest.NewServer(mux)
	t.Cleanup(wol.Close)
	j := s.client()
	j.WOLBase = wol.URL
	j.SearchAPI = "" // what -jw-api="" does
	if _, err := j.FindCandidates(context.Background(), "que tal si sale a predicar los domingos", "", ""); err != nil {
		t.Fatalf("FindCandidates on wol alone: %v", err)
	}
	tokens, searches, _ := s.counts()
	if tokens != 0 || searches != 0 {
		t.Errorf("asked jw.org anyway: %d token fetches, %d searches; want none", tokens, searches)
	}
}

// TestJWAPILiveFindsTheArticleFromTheMisheardSentence is the measurement that
// justified this whole path, against the live service. Skipped unless
// JW_API_LIVE is set.
//
// Measured on 2026-11-29: wol's own search returns 0 results for this
// sentence, because it needs every word and matches whole words. The API
// ranks the right article first.
func TestJWAPILiveFindsTheArticleFromTheMisheardSentence(t *testing.T) {
	if os.Getenv("JW_API_LIVE") == "" {
		t.Skip("live API not asked for: set JW_API_LIVE=1")
	}
	j := &JW{
		HTTP:      &http.Client{Timeout: 20 * time.Second},
		WOLBase:   "https://wol.jw.org",
		SearchAPI: jwSearchAPI,
		TokenURL:  jwTokenURL,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	hits, err := j.SearchJW(ctx, "maqueta el si sale a predicar los domingos")
	if err != nil {
		t.Fatalf("SearchJW on the live API: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("the live API returned nothing")
	}
	t.Logf("first: doc=%d %q (%s)", hits[0].Doc, hits[0].Title, hits[0].Ref)
	if hits[0].Doc != 202011166 {
		t.Errorf("first hit doc = %d (%q), want 202011166 ¿Qué tal si sale a predicar los domingos?",
			hits[0].Doc, hits[0].Title)
	}
}

// TestJWAPILiveReadsWhatWOLCouldNotFind is the end to end proof, through the
// same gate that decides what is read out loud: the sentence the recognizer
// produced returns 0 results on wol, and the bridge must still end up at the
// article the owner asked for. Skipped unless JW_API_LIVE is set.
func TestJWAPILiveReadsWhatWOLCouldNotFind(t *testing.T) {
	if os.Getenv("JW_API_LIVE") == "" {
		t.Skip("live API not asked for: set JW_API_LIVE=1")
	}
	j := &JW{
		HTTP:      &http.Client{Timeout: 20 * time.Second},
		WOLBase:   "https://wol.jw.org",
		SearchAPI: jwSearchAPI,
		TokenURL:  jwTokenURL,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	hits, err := j.FindCandidates(ctx, "maqueta el si sale a predicar los domingos", "", "")
	if err != nil {
		t.Fatalf("FindCandidates: %v", err)
	}
	t.Logf("candidates=%d first: doc=%d %q (%s)", len(hits), hits[0].Doc, hits[0].Title, hits[0].Ref)
	if hits[0].Doc != 202011166 {
		t.Errorf("first candidate = %d (%q), want 202011166", hits[0].Doc, hits[0].Title)
	}
	// And the case the API does NOT fix stays honest: a misheard publication
	// name must not become a confident wrong reading.
	if bad, err := j.FindCandidates(ctx, "misterio del reino", "", ""); err == nil {
		t.Errorf("misterio del reino produced %d candidate(s), first %q: a misheard word must not be read",
			len(bad), bad[0].Title)
	}
}
