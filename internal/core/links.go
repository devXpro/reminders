package core

import (
	"context"
	"crypto/rand"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/devXpro/family-hub/pkg/contract"
)

// MaxURL bounds a link sent to a phone, in bytes: the hub's bound of an alert's url.
const MaxURL = contract.ItemMaxURLBytes

// LinkInput is a link to send: to the people (ids; empty means the caller), with an optional title. From is the
// sender's name as the hub signed it.
type LinkInput struct {
	URL   string
	Title string
	For   []string
	From  string
}

// LinkSent is what became of a link for one person.
type LinkSent struct {
	Person  string // id
	Name    string // their name, "" when unknown
	Me      bool
	Limited string // which limit held the link back (Limit*): nothing was queued; "" when it was queued
}

// checkURL takes a link by the hub's rule of an alert's url (an https URL with a host and no credentials, at most
// MaxURL bytes, with no white space, control or format characters, line separators, '"' or '\\'), whose host is ASCII:
// an internationalized name must come as punycode (xn--...), so that a look-alike shows as what it is, as the hub's
// tabs require of their links.
func checkURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	bad := strings.IndexFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '"' || r == '\\' ||
			r == '\u2028' || r == '\u2029'
	}) >= 0
	switch {
	case raw == "":
		return nil, invalid("The link is empty.")
	case len(raw) > MaxURL:
		return nil, invalid("The link is longer than %d bytes.", MaxURL)
	case bad || !utf8.ValidString(raw):
		return nil, invalid("The link has spaces or characters a link cannot have.")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return nil, invalid("The link must be a full https:// address, e.g. https://maps.app.goo.gl/....")
	}
	if strings.IndexFunc(u.Hostname(), func(r rune) bool { return r >= utf8.RuneSelf }) >= 0 {
		return nil, invalid("The link's host must be written in ASCII: give an internationalized name as punycode (xn--...).")
	}
	return u, nil
}

// SendLink asks the hub to send a link to the phones of each person it is for: one alert item per person, whose tap
// opens the link. The hub reports later what became of each (Result logs it). Neither the link nor its title is
// logged.
func (s *Service) SendLink(ctx context.Context, c Caller, in LinkInput) ([]LinkSent, error) {
	u, err := checkURL(in.URL)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if title != "" {
		if title, err = checkTitle(title); err != nil {
			return nil, err
		}
	}
	people := in.For
	if len(people) == 0 {
		people = []string{c.Sub}
	}
	if people, err = s.checkRecipients(ctx, c, people); err != nil {
		return nil, err
	}
	known, err := s.People(ctx, c)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, k := range known {
		names[k.ID] = k.Name
	}
	b, err := s.box(ctx, c.Acc, true)
	if err != nil {
		return nil, err
	}
	now := s.now()
	host := strings.TrimPrefix(u.Hostname(), "www.")
	item := contract.OutboxItem{Account: c.Acc, Kind: contract.NotifyAlert, Title: host, URL: u.String(),
		CreatedAt: rfc3339(now)}
	if title != "" {
		item.Title, item.Body = clipChars(title, contract.ItemMaxTitle), host
	}
	// The sender's name alone is the subtitle: the module does not know the recipient's language here.
	from := cleanText(in.From)
	out := make([]LinkSent, 0, len(people))
	queued := 0
	for _, person := range people {
		sent := LinkSent{Person: person, Name: names[person], Me: person == c.Sub}
		if sent.Limited = s.guard.link(c.Acc, c.Sub, person, now); sent.Limited != "" {
			out = append(out, sent)
			continue
		}
		it := item
		it.ID = "link:" + strings.ToLower(rand.Text()[:16]) + ":" + callPerson(person)
		it.Person = person
		if !sent.Me && from != "" {
			it.Subtitle = clipChars(from, contract.ItemMaxSubtitle)
		}
		if err := s.addItem(ctx, b, it, now, "", ""); err != nil {
			return nil, err
		}
		queued++
		out = append(out, sent)
	}
	s.log.Info("link queued", "people", queued, "limited", len(people)-queued)
	return out, nil
}
