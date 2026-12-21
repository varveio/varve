// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	siteFileMaxBytes = 64 << 10
	siteNoticeLinks  = 3
	// The top bar has room, from 1024 px, for three links and a button with
	// labels of these lengths, in characters.
	siteNoticeLabel  = 20
	siteButtonLabel  = 24
	siteFooterLabel  = 40
	siteControlsHide = "hide"
	siteControlsShow = "show"

	// A link preview shows about this much of a title and a description.
	sitePageTitle       = 70
	sitePageDescription = 200
)

// Site is what the host of one instance says to its visitors: the content
// of the file `varve ui --site` names, plain text and https links. The
// browser reads it in the answer of /ui/config.
type Site struct {
	Notice *SiteNotice `json:"notice,omitempty"`
	Footer *SiteFooter `json:"footer,omitempty"`
	Page   *SitePage   `json:"page,omitempty"`
	// ReadOnly is accepted only on a read-only server (Options.Validate).
	ReadOnly *SiteReadOnly `json:"read_only,omitempty"`
}

// SiteNotice is a line of text shown above every page, with at most three
// links and one button.
type SiteNotice struct {
	Text   string     `json:"text"`
	Links  []SiteLink `json:"links,omitempty"`
	Button *SiteLink  `json:"button,omitempty"`
}

// SiteFooter is shown under every page: text, links, or both.
type SiteFooter struct {
	Text  *string    `json:"text,omitempty"`
	Links []SiteLink `json:"links,omitempty"`
}

// SitePage is what the document of every page says about the instance
// (injectPage): the title and description a link preview shows. The
// preview runs no script, so the server writes them.
type SitePage struct {
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
}

// SiteLink is a labeled https URL.
type SiteLink struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// SiteReadOnly is how a read-only server presents the controls that edit
// what the record says about a path.
type SiteReadOnly struct {
	// Controls is "hide", which is also what leaving it out means, or "show".
	Controls *string `json:"controls,omitempty"`
	// SaveMessage replaces the browser's own explanation of a refused save.
	SaveMessage *string `json:"save_message,omitempty"`
}

// LoadSite reads and checks the site file at path. An error begins
// "site file PATH: " and names the member at fault.
func LoadSite(path string) (*Site, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		// The cause alone: the message already names the path.
		var cause *fs.PathError
		if errors.As(err, &cause) {
			err = cause.Err
		}
		return nil, fmt.Errorf("site file %s: it cannot be read: %w", path, err)
	}
	if len(data) > siteFileMaxBytes {
		return nil, fmt.Errorf("site file %s: it is longer than %d bytes", path, siteFileMaxBytes)
	}

	site, err := parseSite(data)
	if err != nil {
		return nil, fmt.Errorf("site file %s: %w", path, err)
	}

	return site, nil
}

// parseSite decodes one JSON object with no member it does not know, and
// checks it.
func parseSite(data []byte) (*Site, error) {
	// Editors on Windows begin a file with a byte order mark.
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if err := checkShape("", data, siteFileShape); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()

	var site *Site
	if err := decoder.Decode(&site); err != nil {
		return nil, siteDecodeError(err)
	}
	if _, err := decoder.Token(); site == nil || !errors.Is(err, io.EOF) {
		return nil, errors.New("the file must be one JSON object")
	}

	return site, site.validate()
}

// siteShape is the members a JSON object of the site file may have, or
// the shape of each item of a list. A nil shape is a text.
type siteShape struct {
	members map[string]*siteShape
	item    *siteShape
}

var (
	siteLinkShape = &siteShape{members: map[string]*siteShape{"label": nil, "url": nil}}
	siteLinks     = &siteShape{item: siteLinkShape}
	siteFileShape = &siteShape{members: map[string]*siteShape{
		"notice":    {members: map[string]*siteShape{"text": nil, "links": siteLinks, "button": siteLinkShape}},
		"footer":    {members: map[string]*siteShape{"text": nil, "links": siteLinks}},
		"page":      {members: map[string]*siteShape{"title": nil, "description": nil}},
		"read_only": {members: map[string]*siteShape{"controls": nil, "save_message": nil}},
	}}
)

// checkShape holds the value at where to rules the decoder into Site does
// not keep: it matches a member's name in any case, reads null as absent,
// and takes the last of a repeated member. Every member is spelled exactly
// as shape lists it, given once and not null, and no item of a list is
// null. checkShape leaves a file that is not a JSON object, and a member
// of the wrong type, to the decoder.
func checkShape(where string, data json.RawMessage, shape *siteShape) error {
	if shape == nil {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if shape.item != nil {
		return eachItem(decoder, func(index int, value json.RawMessage) error {
			item := fmt.Sprintf("%s[%d]", where, index)
			if string(value) == "null" {
				return fmt.Errorf("%s must not be null", item)
			}

			return checkShape(item, value, shape.item)
		})
	}

	seen := make(map[string]bool)
	return eachMember(decoder, func(name string, value json.RawMessage) error {
		member := name
		if where != "" {
			member = where + "." + name
		}
		child, listed := shape.members[name]
		switch {
		case !listed:
			return fmt.Errorf("unknown member %q", member)
		case seen[name]:
			return fmt.Errorf("%s is given twice", member)
		case string(value) == "null":
			return fmt.Errorf("%s must not be null", member)
		}
		seen[name] = true

		return checkShape(member, value, child)
	})
}

// eachItem calls visit with each item of the JSON list decoder reads, in
// order. It stops without an error where the input is not a list.
func eachItem(decoder *json.Decoder, visit func(index int, value json.RawMessage) error) error {
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return nil
	}
	for index := 0; decoder.More(); index++ {
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil
		}
		if err := visit(index, value); err != nil {
			return err
		}
	}

	return nil
}

// eachMember calls visit with each member of the JSON object decoder reads,
// in order. It stops without an error where the input is not an object.
func eachMember(decoder *json.Decoder, visit func(name string, value json.RawMessage) error) error {
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	for decoder.More() {
		token, err := decoder.Token()
		name, isName := token.(string)
		var value json.RawMessage
		if err != nil || !isName || decoder.Decode(&value) != nil {
			return nil
		}
		if err := visit(name, value); err != nil {
			return err
		}
	}

	return nil
}

// siteDecodeError says a decoding error in the words of the file, without
// the names of the program's types.
func siteDecodeError(err error) error {
	var wrongType *json.UnmarshalTypeError
	if errors.As(err, &wrongType) {
		if wrongType.Field == "" {
			return errors.New("the file must be one JSON object")
		}
		// The decoder writes links.0.url; validate writes links[0].url.
		return fmt.Errorf("%s has the wrong type", siteIndex.ReplaceAllString(wrongType.Field, "[$1]"))
	}
	if name, found := strings.CutPrefix(err.Error(), "json: unknown field "); found {
		return fmt.Errorf("unknown member %s", name)
	}

	return errors.New("it is not JSON")
}

var siteIndex = regexp.MustCompile(`\.(\d+)`)

// blank says an optional text is given and holds nothing to show.
func blank(text *string) bool {
	return text != nil && strings.TrimSpace(*text) == ""
}

func (site *Site) validate() error {
	if notice := site.Notice; notice != nil {
		if strings.TrimSpace(notice.Text) == "" {
			return errors.New("notice.text must not be empty")
		}
		if len(notice.Links) > siteNoticeLinks {
			return fmt.Errorf("notice.links has %d links, at most %d", len(notice.Links), siteNoticeLinks)
		}
		if err := validateLinks("notice.links", notice.Links, siteNoticeLabel); err != nil {
			return err
		}
		if notice.Button != nil {
			if err := notice.Button.validate("notice.button", siteButtonLabel); err != nil {
				return err
			}
		}
	}
	if footer := site.Footer; footer != nil {
		if blank(footer.Text) {
			return errors.New("footer.text must not be empty")
		}
		if footer.Text == nil && len(footer.Links) == 0 {
			return errors.New("footer must have text or links")
		}
		if err := validateLinks("footer.links", footer.Links, siteFooterLabel); err != nil {
			return err
		}
	}
	if page := site.Page; page != nil {
		if page.Title == nil && page.Description == nil {
			return errors.New("page must have a title or a description")
		}
		if err := validateText("page.title", page.Title, sitePageTitle); err != nil {
			return err
		}
		if err := validateText("page.description", page.Description, sitePageDescription); err != nil {
			return err
		}
	}
	if readOnly := site.ReadOnly; readOnly != nil {
		if controls := readOnly.Controls; controls != nil && *controls != siteControlsHide && *controls != siteControlsShow {
			return fmt.Errorf("read_only.controls must be %q or %q", siteControlsHide, siteControlsShow)
		}
		if blank(readOnly.SaveMessage) {
			return errors.New("read_only.save_message must not be empty")
		}
	}

	return nil
}

// validateText checks an optional text of the page: given, it is not
// blank, is one line without control characters (breaksLine), and has at
// most length characters.
func validateText(where string, text *string, length int) error {
	if text == nil {
		return nil
	}
	if blank(text) {
		return fmt.Errorf("%s must not be empty", where)
	}
	if strings.ContainsFunc(*text, breaksLine) {
		return fmt.Errorf("%s must be one line without control characters", where)
	}
	if count := utf8.RuneCountInString(*text); count > length {
		return fmt.Errorf("%s has %d characters, at most %d", where, count, length)
	}

	return nil
}

// breaksLine reports a character a page's title or description must not
// hold: a control character, which the HTML document cannot carry (NUL) or
// a title does not show (a line feed), or a line or paragraph separator.
func breaksLine(character rune) bool {
	return unicode.IsControl(character) || character == '\u2028' || character == '\u2029'
}

func validateLinks(where string, links []SiteLink, labelLength int) error {
	for index, link := range links {
		if err := link.validate(fmt.Sprintf("%s[%d]", where, index), labelLength); err != nil {
			return err
		}
	}

	return nil
}

func (link SiteLink) validate(where string, labelLength int) error {
	if strings.TrimSpace(link.Label) == "" {
		return fmt.Errorf("%s.label must not be empty", where)
	}
	if length := utf8.RuneCountInString(link.Label); length > labelLength {
		return fmt.Errorf("%s.label has %d characters, at most %d", where, length, labelLength)
	}
	parsed, err := url.Parse(link.URL)
	if err == nil && parsed.Port() != "" {
		_, err = strconv.ParseUint(parsed.Port(), 10, 16)
	}
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" {
		return fmt.Errorf("%s.url must be an https:// URL", where)
	}

	return nil
}
