package delivery

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/oduvan/simgit-delivery-go/internal/deliveryapi"
)

const (
	defaultServer = "https://delivery.simgit.io"
	largest       = 64 << 20 // bytes of an answer. The map of a large city is far below it
)

// patience is how long a request waits for its answer, and how it goes out again.
type patience struct {
	timeout time.Duration // for one try. The question what changed waits up to 20 seconds on the server
	again   time.Duration // in which a request that got no answer goes out again
	pause   time.Duration // before the first new try. Each pause is twice as long as the one before
	longest time.Duration // pause
}

var usual = patience{timeout: 45 * time.Second, again: time.Minute, pause: time.Second, longest: 10 * time.Second}

// OutsideCity is a city as a program outside of the game sees it. It has every method of City, such as Tick and
// Map, what a program needs besides, and what only a program outside can do, such as CodeStatus.
//
// Nothing that is read is kept: every read asks the game. When the game cannot do at all what it is asked, a
// call panics with an *Error, as it does inside of the game. Try gives it back as an ordinary error.
type OutsideCity struct {
	TheCity
	OutsideCalls
	// Me is the company that the player has in this city.
	Me MyCompany
	// Markets are the markets of the city.
	Markets TheMarkets
	// Memory is the memory of the company, which its uploaded programs use too.
	Memory CompanyMemory

	way *outside
}

// Changed is what changed since a tick.
type Changed struct {
	// The newest tick in this answer. Ask again from here.
	Tick int
	// The events of the company, the oldest first.
	Events []Event
	// Every tick, with all that changed in it.
	Ticks []TickChange
}

// Outside is for a program that runs on the player's own machine and controls a company in a live city:
//
//	city, err := delivery.Outside("riverton")
//	...
//	for tick := city.Tick(); ; {
//		changed := city.Changes(tick) // waits a moment when nothing changed
//		for _, event := range changed.Events {
//			...
//		}
//		tick = changed.Tick
//	}
//
// It finds a city by its id or by its name, and checks that the player has a company there. With an empty name it is
// the city in DELIVERY_CITY, or the one that "delivery use" chose.
//
// The key and the server are those of the CLI: what "delivery login" stored, or DELIVERY_KEY and
// DELIVERY_SERVER. The key goes to the server it was made for, and to nobody else.
//
// No event is sent to such a program. It asks what changed.
func Outside(city string) (*OutsideCity, error) { return outsideWith(city, usual) }

func outsideWith(city string, p patience) (*OutsideCity, error) {
	address, err := addressOf(first(os.Getenv("DELIVERY_SERVER"), defaultServer))
	if err != nil {
		return nil, err
	}
	stored, err := storedFor(address)
	if err != nil {
		return nil, err
	}
	s, err := newServer(address, first(os.Getenv("DELIVERY_KEY"), stored.Key), p)
	if err != nil {
		return nil, err
	}
	city = first(city, os.Getenv("DELIVERY_CITY"), stored.City)
	if city == "" {
		return nil, &Error{Text: `say which city: delivery.Outside("riverton"), or choose one with: delivery use <city>`}
	}
	if strings.Trim(city, "0123456789") != "" {
		if city, err = s.named(city); err != nil {
			return nil, err
		}
	}
	way := &outside{server: s, path: "/api/cities/" + city}
	// Anybody may look at a city, and only a company can play. This question goes out once: when the server is not there, the player wants to know it now.
	if err := s.once(http.MethodGet, way.path+"/data/me", nil, "", new(json.RawMessage), false); err != nil {
		return nil, plain(err)
	}
	return &OutsideCity{TheCity: TheCity{way}, OutsideCalls: OutsideCalls{way}, Me: MyCompany{way}, Markets: TheMarkets{way}, Memory: CompanyMemory{way}, way: way}, nil
}

// Changes says what changed after a tick. When nothing did, the game waits up to 20 seconds for the next
// tick. One answer has at most 100 ticks.
func (c *OutsideCity) Changes(since int) Changed { return c.changes(since, "") }

// OwnChanges says only which events your company alone was told of after a tick. When there is none, the game waits up to
// 20 seconds for the next one. One answer looks through up to 1000 ticks.
func (c *OutsideCity) OwnChanges(since int) Changed { return c.changes(since, "&own=true") }

func (c *OutsideCity) changes(since int, more string) Changed {
	var got Changes
	c.way.server.ask(http.MethodGet, c.way.path+"/changes?since="+strconv.Itoa(since)+more, nil, &got)
	changed := Changed{Tick: got.Newest, Ticks: got.Ticks}
	for _, tick := range got.Ticks {
		changed.Events = append(changed.Events, tick.Events...)
	}
	return changed
}

// Read reads any readable data by its name: var m delivery.Map; city.Read("city.map", &m).
func (c *OutsideCity) Read(name string, into any) { c.way.read(name, into) }

// Cities are the cities of the player, and the shared cities that are listed.
func (c *OutsideCity) Cities() []CityEntry {
	var all []CityEntry
	c.way.server.ask(http.MethodGet, "/api/cities", nil, &all)
	return all
}

// outside is the way to the game from outside: one city of one server.
type outside struct {
	server *server
	path   string // of the city
}

func (o *outside) read(name string, into any) {
	o.server.ask(http.MethodGet, o.path+"/data/"+url.PathEscape(name), nil, into)
}

func (o *outside) operate(name string, params map[string]any, into any) {
	o.server.ask(http.MethodPost, o.path+"/operations/"+url.PathEscape(name), params, into)
}

func (o *outside) command(name string, params map[string]any) Answer {
	var got struct {
		Accepted  bool   `json:"accepted"`
		Code      string `json:"code"`
		CommandID string `json:"command_id"`
	}
	o.server.ask(http.MethodPost, o.path+"/commands", map[string]any{"name": name, "params": params}, &got)
	return Answer{Accepted: got.Accepted, Code: got.Code, CommandID: got.CommandID}
}

func (o *outside) subscribe(event string, _ *int, _ func(json.RawMessage) error) {
	panic(&Error{Text: "no event is sent to a program outside of the game, so it asks what changed: " + event})
}

// ---------------------------------------------------------------- the server and the key

// server is one server of the game, with the key that belongs to it.
type server struct {
	address string
	key     string
	patience
	http http.Client
}

func newServer(address, key string, p patience) (*server, error) {
	if strings.IndexFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) >= 0 {
		return nil, &Error{Text: "the access key holds characters that no key has. Copy it again from Settings"}
	}
	if key != "" && strings.HasPrefix(address, "http://") && !own(address) {
		return nil, &Error{Text: address + " is not https, and anybody on the way could read the access key. It was not sent"}
	}
	return &server{address: address, key: key, patience: p, http: http.Client{
		Timeout: p.timeout,
		// A key goes to the server it was made for. No answer can send it elsewhere.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// addressOf reads the address of a server: the scheme, the host and the port, and nothing else. Without a
// scheme it is https.
func addressOf(text string) (string, error) {
	if !strings.Contains(text, "://") {
		text = "https://" + text
	}
	u, err := url.Parse(text)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", &Error{Text: "DELIVERY_SERVER is not the address of a server. It looks like " + defaultServer}
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

// own says whether an address is on this machine. What goes there passes no foreign network.
func own(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
}

// stored is what the CLI keeps for one server.
type stored struct {
	Key  string `json:"key"`
	City string `json:"city"`
}

// storedFor reads the file of the CLI. Its text never goes into an error, because it holds keys.
func storedFor(address string) (stored, error) {
	folder, err := os.UserConfigDir()
	if err != nil {
		return stored{}, nil // the system has no such folder, so nothing was stored
	}
	file := filepath.Join(folder, "delivery", "settings.json")
	text, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return stored{}, nil
	}
	if err != nil {
		return stored{}, &Error{Text: "the settings of the CLI cannot be read: " + err.Error()}
	}
	var all struct {
		Servers map[string]stored `json:"servers"`
	}
	if json.Unmarshal(text, &all) != nil {
		return stored{}, &Error{Text: "the settings in " + file + " cannot be read. Remove the file and sign in again with: delivery login"}
	}
	return all.Servers[address], nil
}

// named finds one of the player's cities by its name, as the CLI compares names.
func (s *server) named(name string) (string, error) {
	var all []CityEntry
	if err := s.once(http.MethodGet, "/api/cities", nil, "", &all, false); err != nil {
		return "", plain(err)
	}
	var found []string
	for _, city := range all {
		if slug(city.Name) == slug(name) {
			found = append(found, city.City)
		}
	}
	switch len(found) {
	case 0:
		return "", &Error{Text: fmt.Sprintf("you have no city %q", name)}
	case 1:
		return found[0], nil
	}
	return "", &Error{Text: fmt.Sprintf("you have %d cities with the name %q. Say which one with its id: %s", len(found), name, strings.Join(found, " or "))}
}

// slug is a name as it is easy to type: small letters and digits, with - for everything else.
func slug(name string) string {
	parts := strings.FieldsFunc(strings.ToLower(name), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) })
	if len(parts) == 0 {
		return name // a name of signs alone, such as !!!
	}
	return strings.Join(parts, "-")
}

// ---------------------------------------------------------------- one request

// noAnswer says that no answer of the game came. perhaps says that the request may have reached it all the
// same.
type noAnswer struct {
	why     string
	perhaps bool
}

func (n *noAnswer) Error() string { return n.why }

// plain is an error as the player gets it.
func plain(err error) error {
	var none *noAnswer
	if errors.As(err, &none) {
		return &Error{Text: none.why}
	}
	return err
}

// ask sends a request and reads the answer. When no answer comes, the same request goes out again for a
// minute, with the same sender's id, and the game does it only once. So a program goes on by itself after the
// server was away for a moment.
func (s *server) ask(method, path string, body map[string]any, into any) {
	var text []byte
	sender, begun := "", time.Time{}
	// The server remembers a sender's id for 100 ticks, counted from the first try. The clock on the wall
	// counts, because the city goes on while a laptop sleeps.
	if method == http.MethodPost {
		text = written(body)
		random := make([]byte, 12)
		_, _ = rand.Read(random) // it never fails
		sender, begun = "go-"+hex.EncodeToString(random), wall()
	}
	perhaps := false
	for pause := s.pause; ; pause = min(2*pause, s.longest) {
		err := s.once(method, path, text, sender, into, perhaps)
		if err == nil {
			return
		}
		var none *noAnswer
		if !errors.As(err, &none) {
			panic(err)
		}
		perhaps = perhaps || none.perhaps
		if begun.IsZero() {
			begun = wall()
		}
		if waited := wall().Sub(begun); waited < 0 || waited+pause > s.again {
			why := none.why
			if method == http.MethodPost && perhaps {
				why += unknown
			}
			panic(&Error{Text: why})
		}
		time.Sleep(pause)
	}
}

// wall is the time on the clock on the wall. Go's other clock stands still while a laptop sleeps.
func wall() time.Time { return time.Now().Round(0) }

const unknown = ". Whether the game did it all the same is not known"

// once sends a request one time. perhaps says that the game may have got it before. Its error is a *noAnswer or
// an *Error.
func (s *server) once(method, path string, body []byte, sender string, into any, perhaps bool) error {
	var out atomic.Bool // something was sent, so that the server may have read it
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{WroteHeaders: func() { out.Store(true) }})
	req, err := http.NewRequestWithContext(ctx, method, s.address+path, bytes.NewReader(body))
	if err != nil {
		return &Error{Text: err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "delivery-go")
	// The game reads from it whether this library and it still fit together.
	req.Header.Set("Delivery-Tool", fmt.Sprintf("go %d", deliveryapi.APIVersion))
	if s.key != "" {
		req.Header.Set("Authorization", "Bearer "+s.key)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Delivery-Sender-Id", sender)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return &noAnswer{fmt.Sprintf("%s does not answer: %v", s.address, reason(err)), out.Load()}
	}
	defer func() { _ = resp.Body.Close() }()
	text, err := io.ReadAll(io.LimitReader(resp.Body, largest))
	if err != nil {
		return &noAnswer{fmt.Sprintf("the answer of %s broke off: %v", s.address, reason(err)), true}
	}
	// A web server in front of the game answers with a page of its own when the game is away.
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind != "application/json" || !json.Valid(text) {
		return &noAnswer{fmt.Sprintf("%s gave no answer of the game (status %d). It may be starting again, or this is not a server of Delivery", s.address, resp.StatusCode), true}
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated {
		if into == nil {
			return nil
		}
		if err := json.Unmarshal(text, into); err != nil {
			return &Error{Text: fmt.Sprintf("the answer of %s cannot be read: %v", s.address, err)}
		}
		return nil
	}
	var said struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	_ = json.Unmarshal(text, &said)
	if said.Error == "" {
		said.Error = fmt.Sprintf("%s answered with the status %d and no reason", s.address, resp.StatusCode)
	}
	switch {
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return &noAnswer{said.Error, resp.StatusCode >= 500}
	case s.key == "" && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden):
		said.Error = "there is no access key for " + s.address + ". Make one there in Settings, and type: delivery login"
	}
	early := resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || said.Code == deliveryapi.CodeToolTooOld || said.Code == deliveryapi.CodeToolTooNew
	if early && perhaps && method == http.MethodPost {
		// The game says this before it looks at the sender's id. So it does not tell what became of the
		// first try, whose answer got lost.
		said.Error += unknown
	}
	return &Error{Text: said.Error, Code: said.Code}
}

// reason is what went wrong on the way, without the address, which the sentence names already.
func reason(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		if u.Timeout() {
			return errors.New("nothing came for too long")
		}
		return u.Err
	}
	return err
}

// first is the first text that is not empty.
func first(texts ...string) string {
	for _, t := range texts {
		if t != "" {
			return t
		}
	}
	return ""
}
