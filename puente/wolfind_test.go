package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func searchFixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/wol-search-domingos.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return string(b)
}

// The search page carries its results in the HTML: a caption with the
// document link and title, and a ref line naming the publication.
func TestParseWOLSearchFindsTheDocuments(t *testing.T) {
	hits := ParseWOLSearch(searchFixture(t))
	if len(hits) < 3 {
		t.Fatalf("found %d results, want at least 3: %+v", len(hits), hits)
	}
	var article *wolHit
	for i := range hits {
		if hits[i].Doc == 202011166 {
			article = &hits[i]
		}
	}
	if article == nil {
		t.Fatalf("the article's own document is missing: %+v", hits)
	}
	if !strings.Contains(article.Title, "predicar los domingos") {
		t.Errorf("title %q", article.Title)
	}
	if !strings.Contains(article.Ref, "Ministerio del Reino 2011") {
		t.Errorf("ref %q, want the publication and year wol itself reports", article.Ref)
	}
}

// Two of the three results only mention the article inside a meeting
// programme. Reading those instead would read the wrong thing out loud.
func TestPickWOLHitPrefersTheArticleItself(t *testing.T) {
	hits := ParseWOLSearch(searchFixture(t))
	got, ok := pickWOLHit(hits, "¿Qué tal si sale a predicar los domingos?", "Ministerio del Reino", "2011")
	if !ok {
		t.Fatal("picked nothing from a search that clearly found the article")
	}
	if got.Doc != 202011166 {
		t.Fatalf("picked %d (%q), want 202011166, the article itself", got.Doc, got.Title)
	}
}

// The owner said the publication and the year; they decide when the titles
// are no help.
func TestPickWOLHitUsesThePublicationAndYear(t *testing.T) {
	hits := []wolHit{
		{Doc: 1, Title: "Sé feliz", Ref: "w 3/15 pág. 4 - La Atalaya 2015"},
		{Doc: 2, Title: "Sé feliz", Ref: "km 5/11 pág. 2 - Ministerio del Reino 2011"},
	}
	got, ok := pickWOLHit(hits, "Sé feliz", "Ministerio del Reino", "2011")
	if !ok || got.Doc != 2 {
		t.Fatalf("picked %+v, want the one from Ministerio del Reino 2011", got)
	}
	got, ok = pickWOLHit(hits, "Sé feliz", "La Atalaya", "")
	if !ok || got.Doc != 1 {
		t.Fatalf("picked %+v, want the Watchtower one", got)
	}
}

// Reading something nobody asked for is worse than saying it was not found.
func TestPickWOLHitRefusesWhenNothingMatches(t *testing.T) {
	hits := ParseWOLSearch(searchFixture(t))
	if got, ok := pickWOLHit(hits, "cómo criar gallinas ponedoras", "", ""); ok {
		t.Fatalf("picked %+v for a title that is not there", got)
	}
}

func TestParseWOLSearchWithNoResults(t *testing.T) {
	if hits := ParseWOLSearch("<html><body><p>nada</p></body></html>"); len(hits) != 0 {
		t.Fatalf("invented %d results: %+v", len(hits), hits)
	}
}

func TestParseWOLDocumentReadsArticleParagraphsInOrder(t *testing.T) {
	b, err := os.ReadFile("testdata/wol-km-201105-article.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	reading, err := ParseWOLDocument(string(b))
	if err != nil {
		t.Fatalf("parse document: %v", err)
	}
	if !strings.Contains(reading.Title, "predicar los domingos") {
		t.Errorf("title %q", reading.Title)
	}
	want := []string{"Era un sábado", "Durante el año 1927", "La mayoría de las personas", "Si usamos parte del domingo"}
	if len(reading.Pieces) != len(want) {
		t.Fatalf("got %d pieces, want %d: %+v", len(reading.Pieces), len(want), reading.Pieces)
	}
	for i, phrase := range want {
		if !strings.Contains(reading.Pieces[i].Text, phrase) {
			t.Errorf("piece %d is %q, want it to contain %q", i, reading.Pieces[i].Text, phrase)
		}
	}
	for i, piece := range reading.Pieces {
		if strings.TrimSpace(piece.Text) == "" {
			t.Errorf("piece %d is empty", i)
		}
		if strings.Contains(piece.Text, "No hay ningún video disponible") || strings.Contains(piece.Text, "hubo un error al cargar el video") {
			t.Errorf("piece %d includes player chrome: %q", i, piece.Text)
		}
	}
}

// The article is questions and answers: its four printed questions are half of
// it. The Watchtower parser has always read the question before its
// paragraph, and a generic reader that drops them reads a mutilated article.
func TestParseWOLDocumentReadsThePrintedQuestions(t *testing.T) {
	b, err := os.ReadFile("testdata/wol-km-201105-article.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	r, err := ParseWOLDocument(string(b))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	all := ""
	for _, p := range r.Pieces {
		all += p.Text + "\n"
	}
	for _, q := range []string{
		"nos enseña lo que hicieron Pablo",
		"dificultades ha vencido el pueblo de Jehová",
		"hace que el domingo sea un buen día",
		"alegría podemos obtener",
	} {
		if !strings.Contains(all, q) {
			t.Errorf("the printed question %q is never read", q)
		}
	}
	// And it is read before the paragraph that answers it, in the same piece,
	// the way the Watchtower reading already sounds.
	first := r.Pieces[0].Text
	iq := strings.Index(first, "nos enseña lo que hicieron Pablo")
	ia := strings.Index(first, "Era un sábado")
	if iq < 0 || ia < 0 || iq > ia {
		t.Errorf("the question must come before its paragraph, got %q", first)
	}
	if !strings.Contains(first, "Párrafo 1. Pregunta:") {
		t.Errorf("piece 0 should announce the paragraph like the Watchtower one: %q", first)
	}
}

// fakeWOL serves the two real fixtures: the search page and the article.
func fakeWOLSite(t *testing.T, asked *string) *JW {
	t.Helper()
	search, err := os.ReadFile("testdata/wol-search-domingos.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	article, err := os.ReadFile("testdata/wol-km-201105-article.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/wol/s/"):
			if asked != nil {
				*asked = r.URL.Query().Get("q")
			}
			_, _ = w.Write(search)
		case strings.HasSuffix(r.URL.Path, "/202011166"):
			_, _ = w.Write(article)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &JW{HTTP: srv.Client(), WOLBase: srv.URL}
}

func TestFindReadingPicksTheArticleAndBringsIt(t *testing.T) {
	var asked string
	j := fakeWOLSite(t, &asked)
	r, hit, err := j.FindReading(context.Background(), "¿Qué tal si sale a predicar los domingos?", "Ministerio del Reino", "2011")
	if err != nil {
		t.Fatalf("FindReading: %v", err)
	}
	if hit.Doc != 202011166 {
		t.Fatalf("brought document %d (%q), want the article 202011166", hit.Doc, hit.Title)
	}
	if !strings.Contains(r.Title, "predicar los domingos") || len(r.Pieces) == 0 {
		t.Fatalf("reading %q with %d pieces", r.Title, len(r.Pieces))
	}
	if !strings.Contains(hit.Ref, "Ministerio del Reino 2011") {
		t.Errorf("ref %q: the spoken answer names the publication from this", hit.Ref)
	}
	if !strings.Contains(asked, "predicar los domingos") {
		t.Errorf("wol was asked %q: the owner's own words must reach the search", asked)
	}
}

// Nothing found means saying so, never reading another document.
func TestFindReadingFailsWhenNothingMatches(t *testing.T) {
	j := fakeWOLSite(t, nil)
	if _, hit, err := j.FindReading(context.Background(), "cómo criar gallinas ponedoras", "", ""); err == nil {
		t.Fatalf("brought %+v for something that is not there", hit)
	}
}

// A document the search names but the site will not serve must fail, not come
// back empty and be read as silence.
func TestFindReadingFailsWhenTheDocumentIsGone(t *testing.T) {
	search, err := os.ReadFile("testdata/wol-search-domingos.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/wol/s/") {
			_, _ = w.Write(search)
			return
		}
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer srv.Close()
	j := &JW{HTTP: srv.Client(), WOLBase: srv.URL}
	if _, _, err := j.FindReading(context.Background(), "¿Qué tal si sale a predicar los domingos?", "", "2011"); err == nil {
		t.Fatal("a document that could not be fetched was reported as a reading")
	}
}

func jwReadingServer(t *testing.T, j *JW) {
	t.Helper()
	old := *svc
	t.Cleanup(func() { svc.Reader.Stop(); *svc = old })
	svc.JW = j
	svc.Reader = &Reader{Voice: &fakeVoice{}, Poll: 2 * time.Millisecond,
		Idle: 5 * time.Millisecond, StartWait: 5 * time.Millisecond}
}

// The spoken answer names the publication wol reported, never one the model
// remembers.
func TestReadFromJWNamesWhatItOpened(t *testing.T) {
	jwReadingServer(t, fakeWOLSite(t, nil))
	got := readFromJW("¿Qué tal si sale a predicar los domingos?", "Ministerio del Reino", "2011")
	if !strings.Contains(got, "predicar los domingos") {
		t.Errorf("answer %q does not name the article", got)
	}
	if !strings.Contains(got, "Ministerio del Reino 2011") {
		t.Errorf("answer %q does not name the publication wol reported", got)
	}
}

// Finding nothing is its own answer: it must not read something else and must
// tell the owner how to help.
func TestReadFromJWSaysWhenItFoundNothing(t *testing.T) {
	jwReadingServer(t, fakeWOLSite(t, nil))
	got := readFromJW("cómo criar gallinas ponedoras", "", "")
	if !strings.Contains(got, "No encontré") {
		t.Fatalf("answer %q should say it found nothing", got)
	}
	if strings.Contains(got, "Voy a leer") {
		t.Fatalf("answer %q reads something the owner never asked for", got)
	}
}

func TestReadFromJWAsksForAName(t *testing.T) {
	jwReadingServer(t, fakeWOLSite(t, nil))
	if got := readFromJW("  ", "La Atalaya", "2011"); !strings.Contains(got, "Dime") {
		t.Fatalf("answer %q", got)
	}
}

// wol reports "km 5/11 pág. 2 - Ministerio del Reino 2011": only the part
// after the dash is a publication anyone says out loud.
func TestWOLSourceKeepsThePublication(t *testing.T) {
	cases := map[string]string{
		"km 5/11 pág. 2 - Ministerio del Reino 2011": "Ministerio del Reino 2011",
		"w22 enero págs. 8-13 - La Atalaya 2022":     "La Atalaya 2022",
		"Ministerio del Reino 2011":                  "Ministerio del Reino 2011",
		"":                                           "",
	}
	for ref, want := range cases {
		if got := wolSource(ref); got != want {
			t.Errorf("wolSource(%q) = %q, want %q", ref, got, want)
		}
	}
}

// A fixture agrees with whatever the parser expects, so only the live site
// can prove the search still works. Skipped unless WOL_LIVE is set:
//
//	WOL_LIVE=1 go test -run TestWOLLive -v
func TestWOLLiveFindsTheOwnersArticle(t *testing.T) {
	if os.Getenv("WOL_LIVE") == "" {
		t.Skip("live site not asked for: set WOL_LIVE=1")
	}
	j := &JW{HTTP: &http.Client{Timeout: 20 * time.Second}, WOLBase: "https://wol.jw.org"}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	r, hit, err := j.FindReading(ctx, "¿Qué tal si sale a predicar los domingos?", "Ministerio del Reino", "2011")
	if err != nil {
		t.Fatalf("FindReading on the live site: %v", err)
	}
	t.Logf("doc=%d ref=%q title=%q pieces=%d", hit.Doc, hit.Ref, r.Title, len(r.Pieces))
	if hit.Doc != 202011166 {
		t.Errorf("live search picked document %d (%q), want 202011166", hit.Doc, hit.Title)
	}
	if len(r.Pieces) == 0 || !strings.Contains(r.Pieces[0].Text, "Era un sábado") {
		t.Errorf("first piece is not the article's first paragraph: %+v", r.Pieces)
	}
	// The same ask with the year the recognizer actually produced that night.
	_, hit2, err := j.FindReading(ctx, "que tal si sale a predicar los domingos", "Ministerio del Reino", "2020")
	if err != nil {
		t.Fatalf("live search with the misheard year 2020: %v", err)
	}
	if hit2.Doc != 202011166 {
		t.Errorf("with year 2020 the live search picked %d (%q)", hit2.Doc, hit2.Title)
	}
}

// wol finds nothing when the query carries the Spanish question marks:
// measured on the live site 2026-11-28, "¿Qué tal si sale a predicar los
// domingos?" returns 0 results and the same words without the marks return 3.
// The owner says the marks and the model writes them, so they are stripped
// before asking.
func TestWOLQueryDropsTheMarksThatBreakTheSearch(t *testing.T) {
	cases := map[string]string{
		"¿Qué tal si sale a predicar los domingos?": "Qué tal si sale a predicar los domingos",
		"«Sé feliz»":                                "Sé feliz",
		"¡Mira!":                                    "Mira",
		"  dos   espacios  ":                        "dos espacios",
		"Juan 3:16":                                 "Juan 3:16",
	}
	for in, want := range cases {
		if got := wolQuery(in); got != want {
			t.Errorf("wolQuery(%q) = %q, want %q", in, got, want)
		}
	}
}

// And the cleaned query is what actually reaches wol.
func TestFindReadingAsksWithoutTheMarks(t *testing.T) {
	var asked string
	j := fakeWOLSite(t, &asked)
	if _, _, err := j.FindReading(context.Background(), "¿Qué tal si sale a predicar los domingos?", "", "2011"); err != nil {
		t.Fatalf("FindReading: %v", err)
	}
	if strings.ContainsAny(asked, "?¿!¡") {
		t.Fatalf("wol was asked %q: those marks return no results at all", asked)
	}
}

// The recognizer heard "dos milonce" and the model turned it into 2020, so a
// search for the right title was thrown away by the year filter and the owner
// got "no encontré nada" for an article that is there (device log,
// 2026-11-28). A year or a publication that does not match must not destroy
// the search: it only decides between results.
func TestFindReadingSurvivesAWrongYear(t *testing.T) {
	j := fakeWOLSite(t, nil)
	r, hit, err := j.FindReading(context.Background(),
		"que tal si sale a predicar los domingos", "Ministerio del Reino", "2020")
	if err != nil {
		t.Fatalf("FindReading with a misheard year: %v", err)
	}
	if hit.Doc != 202011166 {
		t.Fatalf("picked %d (%q), want the article 202011166", hit.Doc, hit.Title)
	}
	if !strings.Contains(r.Title, "predicar los domingos") {
		t.Errorf("reading %q", r.Title)
	}
	// And the spoken answer still names the real year, so the owner hears
	// which one was opened.
	if src := wolSource(hit.Ref); !strings.Contains(src, "2011") {
		t.Errorf("wolSource(%q) = %q: it must say the year wol reported", hit.Ref, src)
	}
}

// A wrong publication must not kill it either.
func TestFindReadingSurvivesAWrongPublication(t *testing.T) {
	j := fakeWOLSite(t, nil)
	if _, hit, err := j.FindReading(context.Background(),
		"que tal si sale a predicar los domingos", "La Atalaya", ""); err != nil || hit.Doc != 202011166 {
		t.Fatalf("picked %+v, err %v: want the article anyway", hit, err)
	}
}

// But when the title alone is ambiguous, the publication still decides.
func TestPickWOLHitStillPrefersTheNamedPublication(t *testing.T) {
	hits := []wolHit{
		{Doc: 1, Title: "Sé feliz", Ref: "w 3/15 pág. 4 - La Atalaya 2015"},
		{Doc: 2, Title: "Sé feliz", Ref: "km 5/11 pág. 2 - Ministerio del Reino 2011"},
	}
	if got, ok := pickWOLHit(hits, "Sé feliz", "Ministerio del Reino", "2011"); !ok || got.Doc != 2 {
		t.Fatalf("picked %+v, want the Ministerio del Reino one", got)
	}
}

// The recognizer glues the start of a phrase: it sent "quetal si sale
// predicar los domingos" and wol returned nothing at all for it (device log
// and live site, 2026-11-28), while the same words without the first one
// return the article. Only a search with ZERO results is retried that way:
// results that simply do not match are a different problem, and retrying
// there would risk reading something else.
func TestFindReadingRetriesWhenTheFirstWordIsGlued(t *testing.T) {
	article, err := os.ReadFile("testdata/wol-km-201105-article.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	search, err := os.ReadFile("testdata/wol-search-domingos.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/wol/s/") {
			q := r.URL.Query().Get("q")
			queries = append(queries, q)
			if strings.HasPrefix(q, "quetal") {
				_, _ = w.Write([]byte("<html><body><p>Sin resultados</p></body></html>"))
				return
			}
			_, _ = w.Write(search)
			return
		}
		_, _ = w.Write(article)
	}))
	defer srv.Close()

	j := &JW{HTTP: srv.Client(), WOLBase: srv.URL}
	r, hit, err := j.FindReading(context.Background(), "quetal si sale predicar los domingos", "Ministerio del Reino", "2011")
	if err != nil {
		t.Fatalf("FindReading: %v", err)
	}
	if hit.Doc != 202011166 || !strings.Contains(r.Title, "predicar los domingos") {
		t.Fatalf("picked %d (%q)", hit.Doc, hit.Title)
	}
	if len(queries) < 2 {
		t.Fatalf("asked wol %d times (%q): it should have retried without the glued word", len(queries), queries)
	}
	if strings.HasPrefix(queries[1], "quetal") {
		t.Errorf("the retry kept the glued word: %q", queries[1])
	}
}

// Asking again with fewer words never loosens what counts as a match: every
// step is judged against everything he said, so an article that is not there
// stays not there, and the number of requests stays small.
func TestShorterSearchesStillFindNothingWhenTheArticleIsNotThere(t *testing.T) {
	var queries []string
	search, _ := os.ReadFile("testdata/wol-search-domingos.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query().Get("q"))
		_, _ = w.Write(search)
	}))
	defer srv.Close()
	j := &JW{HTTP: srv.Client(), WOLBase: srv.URL}
	if _, _, err := j.FindReading(context.Background(), "cómo criar gallinas ponedoras felices", "", ""); err == nil {
		t.Fatal("found something for a title that is not there")
	}
	if len(queries) > 5 {
		t.Fatalf("asked wol %d times (%q): every step is a request", len(queries), queries)
	}
}

// wolPage builds a search page with the real markup, for cases the captured
// fixtures do not contain.
func wolPage(hits []wolHit) string {
	var b strings.Builder
	for _, h := range hits {
		b.WriteString(`<ul class="results"><li class="caption">`)
		b.WriteString(`<a class="lnk" href="/es/wol/d/r4/lp-s/` + strconv.Itoa(h.Doc) + `?q=x&p=par">`)
		b.WriteString(h.Title)
		b.WriteString(`</a></li><li class="result"><ul class="resultItems">`)
		b.WriteString(`<li class="ref">` + h.Ref + `</li></ul></li></ul>`)
	}
	return "<html><body>" + b.String() + "</body></html>"
}

var violenceHits = []wolHit{
	{Doc: 11, Title: "La violencia. Pronto terminará", Ref: "g89 8/5 pág. 3 - ¡Despertad! 1989"},
	{Doc: 12, Title: "La violencia en el mundo", Ref: "w90 1/1 pág. 5 - La Atalaya 1990"},
}

// The owner said just "la violencia" and got nothing, although the article is
// there: the selector demanded two matching title words and his phrase had
// one useful word (measured 2026-11-28). A short title must produce
// candidates.
func TestRankWOLHitsAcceptsAShortTitle(t *testing.T) {
	got := rankWOLHits(violenceHits, "la violencia", "", "")
	if len(got) != 2 {
		t.Fatalf("ranked %d candidates, want both: %+v", len(got), got)
	}
}

// When he does name the publication and the year, there is a clear winner and
// nothing to ask.
func TestRankWOLHitsPutsTheNamedPublicationFirst(t *testing.T) {
	got := rankWOLHits(violenceHits, "la violencia", "Despertad", "1989")
	if len(got) == 0 || got[0].Doc != 11 {
		t.Fatalf("ranked %+v, want the ¡Despertad! 1989 one first", got)
	}
	if hit, ok := pickWOLHit(violenceHits, "la violencia", "Despertad", "1989"); !ok || hit.Doc != 11 {
		t.Fatalf("pickWOLHit chose %+v, ok=%v", hit, ok)
	}
}

// The article still wins over the programmes that merely cite it.
func TestRankWOLHitsStillPrefersTheArticleItself(t *testing.T) {
	hits := ParseWOLSearch(searchFixture(t))
	got := rankWOLHits(hits, "¿Qué tal si sale a predicar los domingos?", "Ministerio del Reino", "2011")
	if len(got) == 0 || got[0].Doc != 202011166 {
		t.Fatalf("ranked %+v, want the article first", got)
	}
}

// Several fit and he named no publication: ask which one instead of guessing,
// naming the first candidate with its publication so a plain "sí" is enough
// (the follow-up sends the question back to the model as history).
func TestReadFromJWAsksWhichOneWhenSeveralFit(t *testing.T) {
	page := wolPage(violenceHits)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/wol/s/") {
			_, _ = w.Write([]byte(page))
			return
		}
		t.Error("it fetched a document instead of asking which one")
		http.NotFound(w, r)
	}))
	defer srv.Close()
	jwReadingServer(t, &JW{HTTP: srv.Client(), WOLBase: srv.URL})

	got := readFromJW("la violencia", "", "")
	if !strings.Contains(got, "Pronto terminará") || !strings.Contains(got, "Despertad") {
		t.Fatalf("answer %q should name the first candidate with its publication", got)
	}
	if !isQuestion(got) {
		t.Fatalf("answer %q must be a question, or the microphone will not open", got)
	}
	if strings.Contains(got, "Voy a leer") {
		t.Fatalf("answer %q read something without asking", got)
	}
}

// One candidate alone needs no question.
func TestReadFromJWReadsWhenOnlyOneFits(t *testing.T) {
	jwReadingServer(t, fakeWOLSite(t, nil))
	got := readFromJW("que tal si sale a predicar los domingos", "", "")
	if !strings.Contains(got, "Voy a leer") {
		t.Fatalf("answer %q: with a single clear match it should just read", got)
	}
}

// The owner asked for "tras la huella de los incas". The article is real —
// "Tras las huellas de los incas", ¡Despertad! 1989, document 101989085 —
// but wol matches whole words, so "huella" against "huellas" returns zero
// (measured 2026-11-28). Searching the most distinctive word alone finds it,
// and what he named about the publication puts it first.
func TestFindLooseFindsItByTheDistinctiveWord(t *testing.T) {
	wide := wolPage([]wolHit{
		{Doc: 101998004, Title: "Cómo perdieron los incas su imperio dorado", Ref: "g98 8/1 págs. 13-18 - ¡Despertad! 1998"},
		{Doc: 101989085, Title: "Tras las huellas de los incas", Ref: "g89 8/2 págs. 15-19 - ¡Despertad! 1989"},
		{Doc: 101992047, Title: "Una mirada a la edad de oro de los Incas", Ref: "g92 22/1 págs. 24-27 - ¡Despertad! 1992"},
	})
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		asked = append(asked, q)
		// Only a search for the distinctive word returns anything, like wol.
		if strings.Contains(q, "huella") || strings.Contains(q, "tras") {
			_, _ = w.Write([]byte("<html><body><p>nada</p></body></html>"))
			return
		}
		_, _ = w.Write([]byte(wide))
	}))
	defer srv.Close()
	j := &JW{HTTP: srv.Client(), WOLBase: srv.URL}

	got, err := j.FindLoose(context.Background(), "tras la huella de los incas", "Despertad", "1989")
	if err != nil {
		t.Fatalf("FindLoose: %v (asked %q)", err, asked)
	}
	if len(got) == 0 || got[0].Doc != 101989085 {
		t.Fatalf("offered %+v, want 101989085 (¡Despertad! 1989)", got)
	}
}

// A loose match is never read on its own: it is not what he asked for word
// for word, so it is offered as a question.
func TestReadFromJWOffersTheLooseMatchInsteadOfReadingIt(t *testing.T) {
	wide := wolPage([]wolHit{
		{Doc: 101989085, Title: "Tras las huellas de los incas", Ref: "g89 8/2 págs. 15-19 - ¡Despertad! 1989"},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/wol/s/") {
			t.Error("it fetched a document instead of offering the loose match")
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query().Get("q")
		if strings.Contains(q, "huella") || strings.Contains(q, "tras") {
			_, _ = w.Write([]byte("<html><body><p>nada</p></body></html>"))
			return
		}
		_, _ = w.Write([]byte(wide))
	}))
	defer srv.Close()
	jwReadingServer(t, &JW{HTTP: srv.Client(), WOLBase: srv.URL})

	got := readFromJW("tras la huella de los incas", "Despertad", "1989")
	if !strings.Contains(got, "Tras las huellas de los incas") {
		t.Fatalf("answer %q should offer the article it did find", got)
	}
	if !isQuestion(got) {
		t.Fatalf("answer %q must be a question so the microphone opens", got)
	}
	if strings.Contains(got, "Voy a leer") {
		t.Fatalf("answer %q read a document he did not ask for word for word", got)
	}
}

// The owner's second ask, against the live site: he says "tras la huella de
// los incas" and the article is "Tras las huellas de los incas". It used to
// cost him a question, because wol matches whole words and his words return
// nothing. With the wildcard wol documents, the search itself finds it:
// "huella* & incas*" returns two documents, one of them the article, so there
// is nothing left to ask.
func TestWOLLiveReadsTheIncasArticle(t *testing.T) {
	if os.Getenv("WOL_LIVE") == "" {
		t.Skip("live site not asked for: set WOL_LIVE=1")
	}
	j := &JW{HTTP: &http.Client{Timeout: 20 * time.Second}, WOLBase: "https://wol.jw.org"}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r, hit, err := j.FindReading(ctx, "tras la huella de los incas", "Despertad", "1989")
	if err != nil {
		t.Fatalf("FindReading on the live site: %v", err)
	}
	t.Logf("read doc=%d %q (%s) pieces=%d", hit.Doc, hit.Title, hit.Ref, len(r.Pieces))
	if hit.Doc != 101989085 {
		t.Errorf("read %d (%q), want 101989085 Tras las huellas de los incas", hit.Doc, hit.Title)
	}
	if len(r.Pieces) == 0 {
		t.Error("the article came back empty")
	}
}

// It read "ASMA, de Índice 1986-2026" out loud (device log, 2026-11-29). The
// Índice is a catalogue of references to other publications: reading one of
// its entries aloud is noise, never what the owner asked for. The article in
// the next attempt, "Qué es el asma" from ¡Despertad! 1990, is the real
// answer.
func TestRankWOLHitsLeavesTheIndexOut(t *testing.T) {
	hits := []wolHit{
		{Doc: 1, Title: "ASMA", Ref: "dx86-26 - Índice 1986-2026"},
		{Doc: 2, Title: "Qué es el asma", Ref: "g90 22/8 págs. 21-23 - ¡Despertad! 1990"},
	}
	got := rankWOLHits(hits, "asma", "", "")
	if len(got) != 1 || got[0].Doc != 2 {
		t.Fatalf("ranked %+v, want only the ¡Despertad! article", got)
	}
	if hit, ok := pickWOLHit(hits, "asma", "", ""); !ok || hit.Doc != 2 {
		t.Fatalf("pickWOLHit chose %+v (ok=%v), want the article", hit, ok)
	}
}

// The same exclusion applies to the loose search, which is where a short word
// like "asma" brings the index up.
func TestFindLooseLeavesTheIndexOut(t *testing.T) {
	page := wolPage([]wolHit{
		{Doc: 1, Title: "ASMA", Ref: "dx86-26 - Índice 1986-2026"},
		{Doc: 2, Title: "El asma y cómo vivir con ella", Ref: "g90 22/8 págs. 21-23 - ¡Despertad! 1990"},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(page))
	}))
	defer srv.Close()
	j := &JW{HTTP: srv.Client(), WOLBase: srv.URL}
	got, err := j.FindLoose(context.Background(), "asma cronica", "", "")
	if err != nil {
		t.Fatalf("FindLoose: %v", err)
	}
	for _, h := range got {
		if h.Doc == 1 {
			t.Fatalf("offered an index entry: %+v", got)
		}
	}
}

// When the bridge offers an article ("¿Quieres Centrarse en los demás?"), a
// plain "sí" has to read THAT article. Leaving it to the model cost the owner
// two turns on the device (log, 2026-11-29): it asked what he wanted to do
// with the article and then said the tool call out loud.
func TestYesReadsTheArticleItJustOffered(t *testing.T) {
	jwReadingServer(t, fakeWOLSite(t, nil))
	jwOffer.remember(wolHit{
		Title: "¿Qué tal si sale a predicar los domingos?",
		Doc:   202011166,
		Ref:   "km 5/11 pág. 2 - Ministerio del Reino 2011",
	})
	got, ok := takeOfferedRead("sí")
	if !ok {
		t.Fatalf("a plain yes did not take the offer, answer %q", got)
	}
	if !strings.Contains(got, "predicar los domingos") || !strings.Contains(got, "Ministerio del Reino 2011") {
		t.Errorf("answer %q must name the article it offered and its publication", got)
	}
	if _, ok := takeOfferedRead("sí"); ok {
		t.Error("the same offer was read twice")
	}
}

// Anything that is not a yes forgets the offer: it answered the question the
// bridge asked, and a later yes must not read an article nobody is talking
// about any more.
func TestAnythingButYesForgetsTheOffer(t *testing.T) {
	jwReadingServer(t, fakeWOLSite(t, nil))
	jwOffer.remember(wolHit{Title: "Centrarse en los demás", Doc: 202011166})
	if got, ok := takeOfferedRead("no, el del Ministerio del Reino"); ok {
		t.Fatalf("read %q for an answer that was not a yes", got)
	}
	if _, ok := takeOfferedRead("sí"); ok {
		t.Error("the offer survived an answer that changed the subject")
	}
}

// An offer from minutes ago is not an answer to anything.
func TestAStaleOfferIsNotRead(t *testing.T) {
	jwReadingServer(t, fakeWOLSite(t, nil))
	jwOffer.remember(wolHit{Title: "Centrarse en los demás", Doc: 202011166})
	jwOffer.Now = func() time.Time { return time.Now().Add(10 * time.Minute) }
	t.Cleanup(func() { jwOffer.Now = nil })
	if got, ok := takeOfferedRead("sí"); ok {
		t.Fatalf("read %q for an offer made ten minutes earlier", got)
	}
}

// The question the bridge asks must leave the offer behind, or the yes has
// nothing to take.
func TestOfferingAnArticleRemembersIt(t *testing.T) {
	search, err := os.ReadFile("testdata/wol-search-domingos.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	article, err := os.ReadFile("testdata/wol-km-201105-article.html")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	// wol finds nothing for the whole phrase and plenty for one word, which
	// is what sent the bridge down the offer path on the device.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/wol/s/") {
			if strings.Contains(strings.TrimSpace(r.URL.Query().Get("q")), " ") {
				_, _ = w.Write([]byte("<html><body><p>Sin resultados</p></body></html>"))
				return
			}
			_, _ = w.Write(search)
			return
		}
		_, _ = w.Write(article)
	}))
	defer srv.Close()

	jwReadingServer(t, &JW{HTTP: srv.Client(), WOLBase: srv.URL})
	jwOffer.clear()
	got := readFromJW("una idea para predicar", "", "")
	if !strings.Contains(got, "¿Quieres") {
		t.Fatalf("answer %q: the bridge should have offered the article it did find", got)
	}
	hits, ok := jwOffer.take()
	if !ok {
		t.Fatalf("the bridge offered %q and remembered nothing", got)
	}
	if !strings.Contains(got, plainTitle(hits[0].Title)) {
		t.Errorf("it offered %q out loud but remembered %q", got, hits[0].Title)
	}
}

// The offer put the article's own title inside the question and came out as
// "¿Quieres ¿Cómo puedo superar la muerte de alguien?" (device log,
// 2026-11-29). The same shape broke the cloud voice on "¡Paz y seguridad!":
// "Invalid text, only punctuation". The title goes in plain and the question
// goes at the end.
func TestTheOfferReadsAsOneSentence(t *testing.T) {
	got := offerSay("No encontré ese nombre exacto. Lo más parecido es", wolHit{
		Title: "¿Cómo puedo superar la muerte de alguien?",
		Ref:   "g 4/11 págs. 6-9 - ¡Despertad! 2011",
	})
	if strings.Count(got, "¿") != 1 || !strings.HasSuffix(got, "?") {
		t.Errorf("answer %q must hold exactly one question, at the end", got)
	}
	if !strings.Contains(got, "Cómo puedo superar la muerte de alguien") {
		t.Errorf("answer %q lost the title", got)
	}
	if !strings.Contains(got, "¡Despertad! 2011") {
		t.Errorf("answer %q does not name the publication", got)
	}
	quoted := offerSay("Encontré varios con ese nombre. El primero es", wolHit{
		Title: "“¡Paz y seguridad!”",
		Ref:   "w10 15/5 págs. 3-4 - La Atalaya 2010",
	})
	if strings.ContainsAny(quoted[:len(quoted)-len("¿Quieres que lo lea?")], "¿¡“”") {
		t.Errorf("answer %q still carries the title's own marks", quoted)
	}
	if !strings.Contains(quoted, "Paz y seguridad") {
		t.Errorf("answer %q lost the title", quoted)
	}
}

// wol needs every word of the search to be in the document, so a long phrase
// comes back empty. The owner read the magazine out loud, "ideas para superar
// la soledad, hacer buenos amigos", and only the last three words were the
// article: "Hacer buenos amigos", ¡Despertad! 2026 núm. 1 (live site,
// 2026-11-29: that phrase returns 0 results, and "hacer buenos amigos"
// returns 40 with the article among them).
func TestSearchLadderEndsWithTheWordsThatAreTheTitle(t *testing.T) {
	got := wolSearchLadder("ideas para superar la soledad, hacer buenos amigos")
	if len(got) == 0 || got[0] != "ideas para superar la soledad, hacer buenos amigos" {
		t.Fatalf("ladder %q must start with his own words", got)
	}
	var tail bool
	for _, q := range got {
		if q == "hacer buenos amigos" {
			tail = true
		}
	}
	if !tail {
		t.Errorf("ladder %q never asks for the three words that are the title", got)
	}
	// The glued first word is still dropped, and nothing is asked twice.
	seen := map[string]bool{}
	for _, q := range got {
		if seen[q] {
			t.Errorf("ladder %q asks %q twice", got, q)
		}
		seen[q] = true
	}
	if len(got) > 5 {
		t.Errorf("ladder %q has %d steps: each one is a request to wol while he waits", got, len(got))
	}
}

// A short title needs no ladder at all.
func TestSearchLadderLeavesShortQueriesAlone(t *testing.T) {
	if got := wolSearchLadder("el asma"); len(got) != 1 || got[0] != "el asma" {
		t.Errorf("ladder for a two word query = %q, want just the query", got)
	}
}

// Among candidates nothing he named can separate, the one whose title holds
// more of his words wins: "Hacer buenos amigos" over "Cómo hacer frente a la
// soledad" for "ideas para superar la soledad, hacer buenos amigos".
func TestRankPrefersTheTitleThatHoldsMoreOfHisWords(t *testing.T) {
	hits := []wolHit{
		{Title: "Cómo hacer frente a la soledad", Doc: 1, Ref: "g80 8/9 - ¡Despertad! 1980"},
		{Title: "Hacer buenos amigos", Doc: 2, Ref: "g26 núm. 1 págs. 10-12 - ¡Despertad! 2026"},
	}
	ranked := rankWOLHits(hits, "ideas para superar la soledad hacer buenos amigos", "", "")
	if len(ranked) == 0 {
		t.Fatal("neither title was accepted")
	}
	if ranked[0].Doc != 2 {
		t.Errorf("ranked %q first, want the title that matches three of his words", ranked[0].Title)
	}
}

// The whole chain on the live site. His own words reach the article, and
// since wol really does have two with almost the same name ("Cómo hacer
// buenos amigos", ¡Despertad! 2016, and "Hacer buenos amigos", ¡Despertad!
// 2026), the year he named is what decides.
func TestWOLLiveFindsTheMagazineArticle(t *testing.T) {
	if os.Getenv("WOL_LIVE") == "" {
		t.Skip("live site not asked for: set WOL_LIVE=1")
	}
	j := &JW{HTTP: &http.Client{Timeout: 20 * time.Second}, WOLBase: "https://wol.jw.org"}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const said = "ideas para superar la soledad, hacer buenos amigos"

	found, err := j.FindCandidates(ctx, said, "", "")
	if err != nil {
		t.Fatalf("FindCandidates on the live site: %v", err)
	}
	var there bool
	for _, h := range found {
		t.Logf("candidate %q | %s", h.Title, h.Ref)
		if fold(h.Title) == "hacer buenos amigos" {
			there = true
		}
	}
	if !there {
		t.Error("the article he asked for is not among the candidates")
	}

	// With the magazine and the year he named, it is no longer a guess.
	_, hit, err := j.FindReading(ctx, said, "Despertad", "2026")
	if err != nil {
		t.Fatalf("FindReading with the year he named: %v", err)
	}
	t.Logf("read doc=%d %q | %s", hit.Doc, hit.Title, hit.Ref)
	if !strings.Contains(hit.Ref, "2026") {
		t.Errorf("picked %q (%s), want the 2026 one", hit.Title, hit.Ref)
	}
}

// wol really has two articles with almost the same name, and the first one
// wol returns is not the one the owner meant ("Cómo hacer buenos amigos",
// ¡Despertad! 2016, before "Hacer buenos amigos", ¡Despertad! 2026). Offering
// only the first turns a yes into the wrong article, so the question names
// both and his answer picks one.
func TestTheQuestionNamesBothAndHisAnswerPicks(t *testing.T) {
	two := []wolHit{
		{Title: "Cómo hacer buenos amigos", Doc: 101, Ref: "g16 núm. 1 págs. 10-11 - ¡Despertad! 2016"},
		{Title: "Hacer buenos amigos", Doc: 102026006, Ref: "g26 núm. 1 págs. 10-12 - ¡Despertad! 2026"},
	}
	say := chooseSay(two)
	for _, want := range []string{"Cómo hacer buenos amigos", "Hacer buenos amigos", "2016", "2026"} {
		if !strings.Contains(say, want) {
			t.Errorf("question %q does not name %q", say, want)
		}
	}
	if strings.Count(say, "¿") != 1 || !strings.HasSuffix(say, "?") {
		t.Errorf("question %q must hold exactly one question, at the end", say)
	}

	cases := map[string]int{
		"el de dos mil veintiséis": 102026006,
		"el del 2026":              102026006,
		"el de 2016":               101,
		"el segundo":               102026006,
		"el primero":               101,
	}
	for said, want := range cases {
		hit, ok := pickFromOffer(said, two)
		if !ok || hit.Doc != want {
			t.Errorf("%q picked %d (%v), want %d", said, hit.Doc, ok, want)
		}
	}
	for _, said := range []string{"no sé", "el de ¡Despertad!", "los dos"} {
		if hit, ok := pickFromOffer(said, two); ok {
			t.Errorf("%q picked %q, but it does not single out one", said, hit.Title)
		}
	}
}

// The answer to a question with two articles in it reads the one he picked,
// without asking the model.
func TestPickingOneOfTwoReadsItRightAway(t *testing.T) {
	jwReadingServer(t, fakeWOLSite(t, nil))
	jwOffer.rememberMany([]wolHit{
		{Title: "Otro artículo", Doc: 999, Ref: "g16 núm. 1 - ¡Despertad! 2016"},
		{Title: "¿Qué tal si sale a predicar los domingos?", Doc: 202011166,
			Ref: "km 5/11 pág. 2 - Ministerio del Reino 2011"},
	})
	got, ok := takeOfferedRead("el del Ministerio del Reino")
	if !ok {
		t.Fatalf("his answer did not pick either one: %q", got)
	}
	if !strings.Contains(got, "predicar los domingos") {
		t.Errorf("answer %q read the wrong one", got)
	}
}

// wol documents its own search operators in the search field itself: "* = uno
// o más caracteres; ? = un carácter; \" \" = frase exacta; & = y; | = o; ! =
// no; () = agrupa combinaciones de palabras".
//
// Measured against the live site (2026-11-29), the wildcard is what fixes the
// whole-word problem that cost a whole extra round trip:
//
//	"tras la huella de los incas"  -> 0 results
//	"huella* & incas*"             -> 2 results, one of them the article
//	"predicar* & domingo*"         -> 40 results, the article first
//
// The OR operator was measured too and rejected: "ideas | superar | soledad |
// hacer | buenos | amigos" returns the Anuario and Éxodo, long documents that
// repeat any one word, and not the article at all.
func TestLadderEndsWithTheWildcardSearch(t *testing.T) {
	got := wolSearchLadder("tras la huella de los incas")
	var wild string
	for _, q := range got {
		if strings.Contains(q, "*") {
			wild = q
		}
	}
	if wild == "" {
		t.Fatalf("ladder %q never tries the wildcard wol documents", got)
	}
	if !strings.Contains(wild, "huella*") || !strings.Contains(wild, "incas*") {
		t.Errorf("wildcard step %q must hold his two longest words", wild)
	}
	if !strings.Contains(wild, "&") {
		t.Errorf("wildcard step %q must require both words: the OR operator brings back the Anuario", wild)
	}
	// A short word with a wildcard matches half the library ("tal*"), and
	// wildcarding every word loses the article: measured 0 hits for
	// "que* & tal* & sale* & predicar* & domingo*".
	for _, q := range wolSearchLadder("¿qué tal si sale a predicar los domingos?") {
		if strings.Contains(q, "tal*") {
			t.Errorf("step %q wildcards a word too short to narrow anything", q)
		}
	}
}

// TestAOneWordTitleIsNotTheAnswerToSeveralWords covers what the owner heard on
// 2026-11-29: he asked for the book "disfruta de la vida para siempre" and the
// bridge read "VIDA", an entry of Perspicacia, out loud. One of his words
// filled that whole title, so it scored 100 % and became the only candidate of
// 40 results, which made it decisive.
func TestAOneWordTitleIsNotTheAnswerToSeveralWords(t *testing.T) {
	hits := []wolHit{
		{Title: "VIDA", Ref: "Perspicacia para comprender las Escrituras, volumen 2", Doc: 1200002000},
		{Title: "ETERNO", Ref: "Perspicacia para comprender las Escrituras, volumen 1", Doc: 1200001000},
	}
	if got := rankWOLHits(hits, "disfruta de la vida para siempre", "", ""); len(got) != 0 {
		t.Fatalf("rankWOLHits kept %d candidate(s), want none: %q",
			len(got), got[0].Title)
	}
	// The real book still has to win when wol returns it.
	real := append([]wolHit{{
		Title: "Disfruta de la vida para siempre",
		Ref:   "Disfruta de la vida para siempre. Curso biblico interactivo",
		Doc:   1102026000,
	}}, hits...)
	got := rankWOLHits(real, "disfruta de la vida para siempre", "", "")
	if len(got) != 1 || got[0].Doc != 1102026000 {
		t.Fatalf("rankWOLHits = %+v, want only the book 1102026000", got)
	}
}

// TestWOLLiveSaysNothingWhenTheBookIsNotThere pins what the owner asked for on
// 2026-11-29, the book "Disfruta de la vida para siempre". Measured on the
// live site, wol's search does not return that book: the 19 results are long
// documents that merely contain those words ("Sirviendo con vida eterna en
// mira", the Anuario 1987, notes on Hebrews). Saying so is the only honest
// answer. The bridge read "VIDA, de Perspicacia, volumen 2" instead, because a
// one-word title filled by one of his words scored 100 %.
func TestWOLLiveSaysNothingWhenTheBookIsNotThere(t *testing.T) {
	if os.Getenv("WOL_LIVE") == "" {
		t.Skip("live site not asked for: set WOL_LIVE=1")
	}
	j := &JW{HTTP: &http.Client{Timeout: 20 * time.Second}, WOLBase: "https://wol.jw.org"}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	hits, err := j.FindCandidates(ctx, "disfruta de la vida para siempre", "", "")
	if err == nil {
		t.Fatalf("FindCandidates returned %d candidate(s), want none: %q (%s)",
			len(hits), hits[0].Title, hits[0].Ref)
	}
	t.Logf("not found, as it should be: %v", err)
}
