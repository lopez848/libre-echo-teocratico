package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type wolHit struct {
	Title string
	Doc   int
	Ref   string
}

var (
	reWOLSearchCaption = regexp.MustCompile(`(?s)<li class="caption">\s*<a class="lnk" href="([^"]+)"[^>]*>(.*?)</a>.*?</li>`)
	reWOLDocID         = regexp.MustCompile(`/wol/d/r4/lp-s/(\d+)`)
	reWOLSearchRef     = regexp.MustCompile(`(?s)<li class="ref">(.*?)</li>`)
	reWOLWord          = regexp.MustCompile(`[\p{L}\p{N}]+`)
)

var wolTitleStopWords = map[string]bool{
	"a": true, "al": true, "articulo": true, "buscar": true, "busca": true,
	"como": true, "con": true, "de": true, "del": true, "el": true, "ella": true,
	"en": true, "es": true, "favor": true, "la": true, "las": true, "le": true,
	"lee": true, "lea": true, "leer": true, "lo": true, "los": true, "me": true,
	"mi": true, "para": true, "por": true, "que": true, "se": true, "si": true,
	"su": true, "sus": true, "un": true, "una": true, "uno": true, "unos": true,
	"unas": true, "y": true, "quiero": true,
}

// ParseWOLSearch extracts each document title, ID, and publication reference
// from the search results page.
func ParseWOLSearch(page string) []wolHit {
	matches := reWOLSearchCaption.FindAllStringSubmatchIndex(page, -1)
	hits := make([]wolHit, 0, len(matches))
	for i, m := range matches {
		docMatch := reWOLDocID.FindStringSubmatch(page[m[2]:m[3]])
		if docMatch == nil {
			continue
		}
		doc, err := strconv.Atoi(docMatch[1])
		if err != nil {
			continue
		}
		end := len(page)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		refMatch := reWOLSearchRef.FindStringSubmatch(page[m[1]:end])
		if refMatch == nil {
			continue
		}
		hits = append(hits, wolHit{
			Title: strings.TrimSpace(cleanHTML(page[m[4]:m[5]])),
			Doc:   doc,
			Ref:   strings.TrimSpace(cleanHTML(refMatch[1])),
		})
	}
	return hits
}

func wolTitleWords(s string) []string {
	words := reWOLWord.FindAllString(fold(s), -1)
	seen := make(map[string]bool, len(words))
	var out []string
	for _, word := range words {
		if wolTitleStopWords[word] || (len(word) == 4 && strings.HasPrefix(word, "20")) || seen[word] {
			continue
		}
		seen[word] = true
		out = append(out, word)
	}
	return out
}

// wolTitleScore scores a title against the words the owner used. A title
// that contains every word he said counts even when the title is longer than
// what he said: he names articles by a few words ("la violencia"), and
// demanding two matching words refused "La violencia. Pronto terminará".
func wolTitleScore(title string, queryWords map[string]bool) (int, bool) {
	titleWords := wolTitleWords(title)
	if len(titleWords) == 0 {
		return 0, false
	}
	matched := 0
	for _, word := range titleWords {
		if queryWords[word] {
			matched++
		}
	}
	if matched == 0 {
		return 0, false
	}
	score := matched * 100 / len(titleWords)
	coversQuery := matched >= len(queryWords)
	// A title that holds just ONE of his words is a coincidence, not an
	// answer, however short that title is. He asked for "disfruta de la vida
	// para siempre" and the bridge read "VIDA", an entry of Perspicacia,
	// because that single word filled the whole title and scored 100 %
	// (device log, 2026-11-29). The length of the title was never the point:
	// what decides is how much of what HE said the title holds.
	if !coversQuery && (score < 50 || matched < 2) {
		return 0, false
	}
	return score, true
}

// wolUnreadable reports whether a result is not something anyone would want
// read out loud. The Índice is a catalogue of references to other
// publications, and the bridge read one of its entries aloud ("Voy a leer
// ASMA, de Índice 1986-2026") before this check existed.
func wolUnreadable(hit wolHit) bool {
	src := fold(wolSource(hit.Ref))
	return strings.HasPrefix(src, "indice") || strings.Contains(src, "indice de las publicaciones")
}

// wolDecisive scores only what can honestly decide which document to read
// out loud: the publication and the year the owner named, and a title that is
// exactly what he said. Title similarity is NOT decisive — "La violencia en
// el mundo" is not a better answer than "La violencia. Pronto terminará" just
// because it has fewer words.
func wolDecisive(hit wolHit, query, publication, year string) int {
	n := 0
	ref := fold(hit.Ref)
	if publication = fold(strings.TrimSpace(publication)); publication != "" && strings.Contains(ref, publication) {
		n += 2
	}
	if year = fold(strings.TrimSpace(year)); year != "" && strings.Contains(ref, year) {
		n += 2
	}
	if fold(hit.Title) == fold(query) {
		n++
	}
	return n
}

// rankWOLHits returns the results that could be what the owner asked for,
// best first: what he named decides, and title similarity only orders the
// rest.
func rankWOLHits(hits []wolHit, query, publication, year string) []wolHit {
	queryWords := make(map[string]bool)
	for _, word := range wolTitleWords(query) {
		queryWords[word] = true
	}
	if len(queryWords) == 0 {
		return nil
	}
	type ranked struct {
		hit      wolHit
		decisive int
		held     int // how many of his words the title holds
	}
	var out []ranked
	for _, hit := range hits {
		if wolUnreadable(hit) {
			continue
		}
		if _, ok := wolTitleScore(hit.Title, queryWords); !ok {
			continue
		}
		held := 0
		for _, tw := range wolTitleWords(hit.Title) {
			if queryWords[tw] {
				held++
			}
		}
		out = append(out, ranked{hit, wolDecisive(hit, query, publication, year), held})
	}
	// What he named comes first, then the title that holds more of his words:
	// "Hacer buenos amigos" over "Cómo hacer frente a la soledad". Among
	// equals the order wol returned is kept: its own relevance is a better
	// signal than any guess of mine, and a shorter title is not a better
	// answer, which is why the count of words is compared and not what
	// fraction of the title they are.
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].decisive != out[j].decisive {
			return out[i].decisive > out[j].decisive
		}
		return out[i].held > out[j].held
	})
	hitsOut := make([]wolHit, len(out))
	for i, r := range out {
		hitsOut[i] = r.hit
	}
	return hitsOut
}

// wolAmbiguous reports whether the owner has to be asked which one. Several
// candidates and nothing he said to separate them is a question, not a guess:
// reading the wrong article out loud is the one thing this must never do.
func wolAmbiguous(hits []wolHit, query, publication, year string) bool {
	ranked := rankWOLHits(hits, query, publication, year)
	if len(ranked) < 2 {
		return false
	}
	return wolDecisive(ranked[0], query, publication, year) <=
		wolDecisive(ranked[1], query, publication, year)
}

func pickWOLHit(hits []wolHit, query, publication, year string) (wolHit, bool) {
	ranked := rankWOLHits(hits, query, publication, year)
	if len(ranked) == 0 {
		return wolHit{}, false
	}
	if wolAmbiguous(hits, query, publication, year) {
		return wolHit{}, false
	}
	return ranked[0], true
}

// ParseWOLDocument turns the text blocks in a wol document into speakable
// pieces, leaving player and navigation content outside the article unread.
func ParseWOLDocument(page string) (Reading, error) {
	var reading Reading
	// A printed question belongs to the paragraph that answers it, so it is
	// held until that paragraph arrives and read first, the way
	// ParseStudyArticle already sounds for the Watchtower.
	var question string
	var qNums []int
	for _, m := range reElem.FindAllStringSubmatch(articleBody(page), -1) {
		tag, class, inner := m[1], elemClass(m[2]), m[3]
		text := strings.TrimSpace(cleanHTML(inner))
		if text == "" {
			continue
		}
		switch {
		case tag == "h1":
			if reading.Title == "" {
				reading.Title = text
			}
		case tag == "p" && (class == "st" || strings.Contains(class, "documentTitle")):
			if reading.Title == "" {
				reading.Title = text
			}
		case tag == "p" && strings.Contains(class, "qu"):
			if lead := reLeadNums.FindStringSubmatch(text); lead != nil {
				qNums = numsOf(lead[1])
				text = strings.TrimSpace(text[len(lead[0]):])
			} else {
				qNums = nil
			}
			question = trimCitations(text)
		case tag == "p" || tag == "li":
			para := 0
			if number := reParaNum.FindStringSubmatch(text); number != nil {
				para, _ = strconv.Atoi(number[1])
				text = strings.TrimSpace(text[len(number[0]):])
			}
			text = strings.TrimSpace(spoken(trimCitations(text)))
			if question != "" && text != "" {
				nums := qNums
				if len(nums) == 0 && para > 0 {
					nums = []int{para}
				}
				if head := strings.TrimSpace(paraLabel(nums) + " " + spoken(question)); head != "" {
					text = head + " " + text
				}
				question, qNums = "", nil
			}
			if text != "" && !strings.Contains(text, "No hay ningún video disponible") && !strings.Contains(text, "hubo un error al cargar el video") {
				reading.Pieces = append(reading.Pieces, ReadPiece{Para: para, Text: text})
			}
		case tag == "h2" || tag == "h3":
			reading.Pieces = append(reading.Pieces, ReadPiece{Text: spoken(text), Pause: true})
		}
	}
	if reading.Title == "" || len(reading.Pieces) == 0 {
		return reading, errors.New("wol document: no text found")
	}
	return reading, nil
}

// wolQuery cleans what the owner said into something wol can search.
//
// The Spanish question marks break the search outright: on 2026-11-28 the
// live site returned 0 results for "¿Qué tal si sale a predicar los
// domingos?" and 3 for the same words without them. Quotes do the same, and
// the model writes both. Accents are kept: those work.
func wolQuery(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '¿', '?', '¡', '!', '«', '»', '"', '\u201c', '\u201d', '\u2018', '\u2019':
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// wolTailWords keeps his own words, in his own order, without the glue.
//
// It keeps the spelling wol indexes (accents included) and only drops the
// words that carry no subject, so a shorter search is still made of what he
// said.
func wolTailWords(query string) []string {
	var out []string
	for _, w := range strings.Fields(query) {
		plain := strings.Trim(w, ".,;:\u2026")
		if plain == "" || wolTitleStopWords[fold(plain)] {
			continue
		}
		out = append(out, plain)
	}
	return out
}

// wolSearchLadder is what to ask wol, from his exact words down to the
// shortest phrase still worth a search.
//
// wol needs every word to be in the document, so a long phrase returns
// nothing at all. The owner read a magazine out loud, "ideas para superar la
// soledad, hacer buenos amigos": the live site returns 0 results for that and
// 40 for "hacer buenos amigos", which is the article itself (¡Despertad!
// 2026 núm. 1). The first steps drop the first word, for the recognizer
// that glues it ("quetal si sale..."), and the last ones keep the end of what
// he said, where the title usually is.
func wolSearchLadder(query string) []string {
	var out []string
	add := func(words []string) {
		if len(words) == 0 {
			return
		}
		q := strings.Join(words, " ")
		for _, old := range out {
			if old == q {
				return
			}
		}
		out = append(out, q)
	}
	words := strings.Fields(query)
	add(words)
	// One word dropped, for the recognizer that glues the first one
	// ("quetal si sale..."). A second drop was never what found an article,
	// and every step costs a request while he waits.
	if len(words) > 4 {
		add(words[1:])
	}
	tail := wolTailWords(query)
	for _, n := range []int{3, 2} {
		if len(tail) > n {
			add(tail[len(tail)-n:])
		}
	}
	if wild := wolWildcardSearch(tail); wild != "" {
		out = append(out, wild)
	}
	return out
}

// wolWildcardMinWord is how long a word has to be before a wildcard on it
// narrows anything. "tal*" matches half the library; "huella*" matches the
// article.
const wolWildcardMinWord = 5

// wolWildcardSearch asks for his two longest words with the wildcard wol
// documents in its own search field ("* = uno o más caracteres").
//
// This is what the whole-word problem needed. Measured on the live site
// (2026-11-29): "tras la huella de los incas" returns nothing, because the
// article says "las huellas", while "huella* & incas*" returns two documents
// and one of them is the article. The AND is deliberate: the OR operator
// brings back the Anuario and Éxodo, long documents that repeat any one of
// his words, and not the article at all. Wildcarding every word was measured
// too and loses the article ("que* & tal* & sale* & predicar* & domingo*",
// 3 results, none of them it).
func wolWildcardSearch(tail []string) string {
	var long []string
	for _, w := range tail {
		if len([]rune(w)) >= wolWildcardMinWord {
			long = append(long, w)
		}
	}
	if len(long) < 2 {
		return ""
	}
	sort.SliceStable(long, func(i, j int) bool {
		return len([]rune(long[i])) > len([]rune(long[j]))
	})
	pick := long[:2]
	// Back into the order he said them: a search reads better in the log.
	var words []string
	for _, w := range tail {
		for _, p := range pick {
			if p == w {
				words = append(words, w+"*")
			}
		}
	}
	return strings.Join(words, " & ")
}

// FindReading searches wol for what the owner asked for and brings back the
// document itself, ready to be spoken.
//
// The search is the owner's own words: wol indexes the text, so its own
// ranking does most of the work, and pickWOLHit only has to refuse the
// results that merely cite what he asked for.
func (j *JW) FindCandidates(ctx context.Context, query, publication, year string) ([]wolHit, error) {
	query = wolQuery(query)
	if query == "" {
		return nil, errors.New("wol: nothing to search for")
	}
	// jw.org's own search goes first when it is configured. It ranks by
	// relevance and tolerates a wrong word, which is what this owner's
	// recognizer produces; wol needs every word and matches whole words, so
	// one misheard word empties it. Its results still go through the same
	// gate, so a confident ranking can never make the bridge read a document
	// that holds nothing of what he said.
	if j.SearchAPI != "" {
		hits, err := j.SearchJW(ctx, query)
		if err != nil {
			logf("jw search failed, falling back to wol: %v", err)
		} else {
			ranked := narrowWOLHits(hits, query, publication, year)
			logf("jw search: %q, %d results, %d candidates", query, len(hits), len(ranked))
			if len(ranked) > 0 {
				return ranked, nil
			}
		}
	}
	// The recognizer glues the start of a phrase ("¿Qué tal" came through as
	// "quetal"), and one word that exists nowhere makes wol return nothing at
	// all. When that happens, drop the first word and ask again. Only an
	// empty answer is retried: results that merely do not match mean the
	// article is not there, and retrying would risk reading something else.
	// Every step is judged against everything he said, so a shorter search
	// can only change which documents wol offers, never what counts as a
	// match: that is what makes asking again safe.
	for step, ask := range wolSearchLadder(query) {
		page, err := j.get(ctx, j.WOLBase+"/es/wol/s/r4/lp-s?q="+url.QueryEscape(ask))
		if err != nil {
			return nil, fmt.Errorf("wol search: %w", err)
		}
		hits := ParseWOLSearch(string(page))
		ranked := narrowWOLHits(hits, query, publication, year)
		// Say what was actually searched for, the first step included. The
		// log used to skip step 0, so when the bridge read the wrong
		// document there was no way to tell what the owner had said: the
		// words he used are only logged when nothing is found at all
		// (device log, 2026-11-29).
		logf("wol search step %d: %q, %d results, %d candidates",
			step, ask, len(hits), len(ranked))
		if len(ranked) > 0 {
			return ranked, nil
		}
	}
	return nil, fmt.Errorf("wol: nothing found for %q", query)
}

// narrowWOLHits ranks one page of results.
//
// The publication and the year narrow the choice, they do not gate it. The
// recognizer mishears years ("dos mil once" came through as 2020), and a
// wrong one must not turn a title that is there into nothing: the spoken
// answer names what wol reported, so the owner hears which one was opened.
func narrowWOLHits(hits []wolHit, query, publication, year string) []wolHit {
	ranked := rankWOLHits(hits, query, publication, year)
	if len(ranked) == 0 && year != "" {
		ranked = rankWOLHits(hits, query, publication, "")
	}
	if len(ranked) == 0 && publication != "" {
		ranked = rankWOLHits(hits, query, "", "")
	}
	return ranked
}

// FindLoose is the last resort when nothing matches what he said word for
// word. wol matches whole words, so one wrong ending empties the search: the
// owner asked for "tras la huella de los incas" and the article is "Tras las
// huellas de los incas" (¡Despertad! 1989). Searching the most distinctive
// word alone finds it, and the publication he named puts it first.
//
// What comes back is never read on its own: it is not what he asked for, so
// the caller offers it as a question.
func (j *JW) FindLoose(ctx context.Context, query, publication, year string) ([]wolHit, error) {
	words := wolTitleWords(wolQuery(query))
	if len(words) == 0 {
		return nil, errors.New("wol: nothing to search for")
	}
	// Longest first: the distinctive word carries the subject ("incas"),
	// while the short ones are the glue that the recognizer also mangles.
	sort.SliceStable(words, func(i, j int) bool { return len(words[i]) > len(words[j]) })
	queryWords := make(map[string]bool, len(words))
	for _, w := range words {
		queryWords[w] = true
	}
	for i, word := range words {
		if i >= 2 {
			break
		}
		page, err := j.get(ctx, j.WOLBase+"/es/wol/s/r4/lp-s?q="+url.QueryEscape(word))
		if err != nil {
			return nil, fmt.Errorf("wol search %q: %w", word, err)
		}
		hits := ParseWOLSearch(string(page))
		// Keep only the results that share a word with what he said, then let
		// the publication and the year he named decide the order.
		var plausible []wolHit
		for _, hit := range hits {
			if wolUnreadable(hit) {
				continue
			}
			for _, tw := range wolTitleWords(hit.Title) {
				if queryWords[tw] {
					plausible = append(plausible, hit)
					break
				}
			}
		}
		if len(plausible) == 0 {
			continue
		}
		sort.SliceStable(plausible, func(a, b int) bool {
			return wolDecisive(plausible[a], "", publication, year) >
				wolDecisive(plausible[b], "", publication, year)
		})
		logf("wol loose search: %q, %d results, offering %q", word, len(hits), plausible[0].Title)
		return plausible, nil
	}
	return nil, fmt.Errorf("wol: nothing close to %q", query)
}

// Document brings one wol document, ready to be spoken.
func (j *JW) Document(ctx context.Context, hit wolHit) (Reading, error) {
	doc, err := j.get(ctx, fmt.Sprintf("%s/es/wol/d/r4/lp-s/%d", j.WOLBase, hit.Doc))
	if err != nil {
		return Reading{}, fmt.Errorf("wol document %d: %w", hit.Doc, err)
	}
	r, err := ParseWOLDocument(string(doc))
	if err != nil {
		return Reading{}, fmt.Errorf("wol document %d: %w", hit.Doc, err)
	}
	return r, nil
}

// FindReading is the whole thing for one clear answer: search, pick, fetch.
// It refuses an ambiguous title, which the voice tool turns into a question.
func (j *JW) FindReading(ctx context.Context, query, publication, year string) (Reading, wolHit, error) {
	ranked, err := j.FindCandidates(ctx, query, publication, year)
	if err != nil {
		return Reading{}, wolHit{}, err
	}
	if wolAmbiguous(ranked, wolQuery(query), publication, year) {
		return Reading{}, ranked[0], fmt.Errorf("wol: several documents match %q", query)
	}
	r, err := j.Document(ctx, ranked[0])
	if err != nil {
		return Reading{}, ranked[0], err
	}
	return r, ranked[0], nil
}

// wolSource turns the reference wol reports ("km 5/11 pág. 2 - Ministerio del
// Reino 2011") into the publication to say out loud. Spoken answers name the
// publication from this, never from the model's own memory.
func wolSource(ref string) string {
	if i := strings.LastIndex(ref, " - "); i >= 0 {
		return strings.TrimSpace(ref[i+3:])
	}
	return strings.TrimSpace(ref)
}
