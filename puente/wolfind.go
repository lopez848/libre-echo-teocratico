package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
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

func wolTitleMatch(title string, queryWords map[string]bool) (int, bool) {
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
	if matched == 0 || (len(titleWords) > 2 && matched < 2) {
		return 0, false
	}
	score := matched * 100 / len(titleWords)
	return score, score >= 50 || len(titleWords) <= 2
}

// pickWOLHit chooses the closest title match, using requested publication
// details to distinguish otherwise similar results.
func pickWOLHit(hits []wolHit, query, publication, year string) (wolHit, bool) {
	queryWords := make(map[string]bool)
	for _, word := range wolTitleWords(query) {
		queryWords[word] = true
	}
	if len(queryWords) == 0 {
		return wolHit{}, false
	}
	publication = fold(strings.TrimSpace(publication))
	year = strings.TrimSpace(year)

	best := wolHit{}
	bestScore, tied := 0, false
	for _, hit := range hits {
		ref := fold(hit.Ref)
		if publication != "" && !strings.Contains(ref, publication) {
			continue
		}
		if year != "" && !strings.Contains(ref, fold(year)) {
			continue
		}
		score, matches := wolTitleMatch(hit.Title, queryWords)
		if !matches {
			continue
		}
		if score > bestScore {
			best, bestScore, tied = hit, score, false
		} else if score == bestScore {
			tied = true
		}
	}
	if bestScore == 0 || tied {
		return wolHit{}, false
	}
	return best, true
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

// FindReading searches wol for what the owner asked for and brings back the
// document itself, ready to be spoken.
//
// The search is the owner's own words: wol indexes the text, so its own
// ranking does most of the work, and pickWOLHit only has to refuse the
// results that merely cite what he asked for.
func (j *JW) FindReading(ctx context.Context, query, publication, year string) (Reading, wolHit, error) {
	query = wolQuery(query)
	if query == "" {
		return Reading{}, wolHit{}, errors.New("wol: nothing to search for")
	}
	// The recognizer glues the start of a phrase ("¿Qué tal" came through as
	// "quetal"), and one word that exists nowhere makes wol return nothing at
	// all. When that happens, drop the first word and ask again. Only an
	// empty answer is retried: results that merely do not match mean the
	// article is not there, and retrying would risk reading something else.
	var hits []wolHit
	words := strings.Fields(query)
	for attempt := 0; ; attempt++ {
		page, err := j.get(ctx, j.WOLBase+"/es/wol/s/r4/lp-s?q="+url.QueryEscape(strings.Join(words, " ")))
		if err != nil {
			return Reading{}, wolHit{}, fmt.Errorf("wol search: %w", err)
		}
		hits = ParseWOLSearch(string(page))
		if len(hits) > 0 || attempt >= 2 || len(words) <= 3 {
			if attempt > 0 {
				// Say what was actually searched for: the log otherwise shows
				// only what the owner said, and the retries are invisible.
				logf("wol search: %q after dropping %d word(s), %d results",
					strings.Join(words, " "), attempt, len(hits))
			}
			break
		}
		words = words[1:]
	}
	// The publication and the year narrow the choice, they do not gate it.
	// The recognizer mishears years ("dos mil once" came through as 2020), and
	// a wrong one must not turn a title that is there into "nothing found":
	// the spoken answer names the publication wol reported, so the owner
	// hears which one was opened.
	hit, ok := pickWOLHit(hits, query, publication, year)
	if !ok && year != "" {
		hit, ok = pickWOLHit(hits, query, publication, "")
	}
	if !ok && publication != "" {
		hit, ok = pickWOLHit(hits, query, "", "")
	}
	if !ok {
		return Reading{}, wolHit{}, fmt.Errorf("wol: nothing found for %q", query)
	}
	doc, err := j.get(ctx, fmt.Sprintf("%s/es/wol/d/r4/lp-s/%d", j.WOLBase, hit.Doc))
	if err != nil {
		return Reading{}, hit, fmt.Errorf("wol document %d: %w", hit.Doc, err)
	}
	r, err := ParseWOLDocument(string(doc))
	if err != nil {
		return Reading{}, hit, fmt.Errorf("wol document %d: %w", hit.Doc, err)
	}
	return r, hit, nil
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
