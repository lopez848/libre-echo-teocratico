package main

import (
	"errors"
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
