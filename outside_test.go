package delivery_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	delivery "github.com/oduvan/simgit-delivery-go"
	"github.com/oduvan/simgit-delivery-go/internal/deliveryapi"
)

const key = "dlv_a-key-that-nobody-may-see"

// asked is one request that came.
type asked struct {
	line, key, sender, tool, from string
	body                          string
}

// answers is a made-up server over HTTP: it gives its answers in order, and keeps every request.
type answers struct {
	*httptest.Server
	mu    sync.Mutex
	asked []asked
	next  []func(w http.ResponseWriter)
}

func newAnswers(t *testing.T) *answers {
	a := &answers{}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		a.mu.Lock()
		a.asked = append(a.asked, asked{r.Method + " " + r.URL.RequestURI(), r.Header.Get("Authorization"), r.Header.Get("Delivery-Sender-Id"), r.Header.Get("Delivery-Tool"), r.RemoteAddr, string(body)})
		do := says(500, `{"error":"nobody expected this request"}`)
		if len(a.next) > 0 {
			do, a.next = a.next[0], a.next[1:]
		}
		a.mu.Unlock()
		do(w)
	}))
	t.Cleanup(a.Close)
	return a
}

func says(status int, text string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, text)
	}
}

func ok(text string) func(w http.ResponseWriter) { return says(200, text) }

func hangsUp(http.ResponseWriter) { panic(http.ErrAbortHandler) }

func (a *answers) will(do ...func(w http.ResponseWriter)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.next = append(a.next, do...)
}

// came gives what was asked since the last time.
func (a *answers) came() []asked {
	a.mu.Lock()
	defer a.mu.Unlock()
	all := a.asked
	a.asked = nil
	return all
}

func (a *answers) lines() []string {
	var all []string
	for _, one := range a.came() {
		all = append(all, one.line)
	}
	return all
}

const aCity = `{"tick":9,"day":1}`

// alone gives the test a home of its own, and the made-up server in the environment.
func alone(t *testing.T) *answers {
	a := newAnswers(t)
	home := t.TempDir()
	for name, value := range map[string]string{"HOME": home, "AppData": home, "XDG_CONFIG_HOME": "", "DELIVERY_SERVER": a.URL, "DELIVERY_KEY": key, "DELIVERY_CITY": ""} {
		t.Setenv(name, value)
	}
	return a
}

func connected(t *testing.T) (*answers, *delivery.OutsideCity) {
	t.Helper()
	a := alone(t)
	a.will(ok(aCity))
	city, err := delivery.OutsideQuick("3", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	a.came()
	return a, city
}

// store writes what "delivery login" and "delivery use" write.
func store(t *testing.T, text string) {
	t.Helper()
	folder, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(folder, "delivery"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "delivery", "settings.json"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// says checks an error, and that it shows no key.
func wrong(t *testing.T, err error, want string) *delivery.Error {
	t.Helper()
	var e *delivery.Error
	if !errors.As(err, &e) || !strings.Contains(e.Text, want) || strings.Contains(e.Text, "dlv_") {
		t.Errorf("it says %v, and not %q", err, want)
		return &delivery.Error{}
	}
	return e
}

func fails(t *testing.T, want, city string) {
	t.Helper()
	_, err := delivery.OutsideQuick(city, time.Minute)
	wrong(t, err, want)
}

func TestACityByItsIdAndByItsName(t *testing.T) {
	a := alone(t)
	a.will(ok(aCity))
	if city, err := delivery.Outside("3"); err != nil || city == nil {
		t.Fatal(err)
	}
	if got := a.came(); len(got) != 1 || got[0].line != "GET /api/cities/3/data/me" || got[0].key != "Bearer "+key {
		t.Errorf("it asked %+v", got)
	}
	cities := ok(`[{"city":"3","name":"My Test Town"},{"city":"4","name":"Riverton"},{"city":"5","name":"riverton!"}]`)
	a.will(cities, ok(aCity), cities, cities)
	if _, err := delivery.Outside("my-test-town"); err != nil {
		t.Error(err)
	}
	if got := a.lines(); !slices.Equal(got, []string{"GET /api/cities", "GET /api/cities/3/data/me"}) {
		t.Errorf("it asked %v", got)
	}
	fails(t, `you have 2 cities with the name "Riverton". Say which one with its id: 4 or 5`, "Riverton")
	fails(t, `you have no city "nowhere"`, "nowhere")
}

func TestTheKeyAndTheCityOfTheCLI(t *testing.T) {
	a := alone(t)
	t.Setenv("DELIVERY_KEY", "")
	fails(t, "say which city", "")
	store(t, `{"servers":{"`+a.URL+`":{"key":"dlv_kept","city":"7"},"https://delivery.simgit.io":{"key":"dlv_of-another-server"}}}`)
	a.will(ok(aCity), ok(aCity), ok(aCity), ok(aCity))
	var got []string
	connect := func(city string) {
		if _, err := delivery.Outside(city); err != nil {
			t.Error(err)
		}
		one := a.came()[0]
		got = append(got, strings.Split(one.line, "/")[3]+" "+one.key)
	}
	connect("")
	t.Setenv("DELIVERY_CITY", "8")
	connect("")
	connect("9")
	t.Setenv("DELIVERY_KEY", key)
	connect("")
	if want := []string{"7 Bearer dlv_kept", "8 Bearer dlv_kept", "9 Bearer dlv_kept", "8 Bearer " + key}; !slices.Equal(got, want) {
		t.Errorf("it used %v", got)
	}
	store(t, `{"servers": {"https://a": {"key": "dlv_secret`)
	fails(t, "Remove the file and sign in again", "3")
}

func TestTheKeyGoesOnlyWhereItMay(t *testing.T) {
	a, other := alone(t), newAnswers(t)
	a.will(func(w http.ResponseWriter) {
		w.Header().Set("Location", other.URL+"/api/cities/3/data/city")
		w.WriteHeader(302)
	})
	fails(t, "gave no answer of the game (status 302)", "3")
	if got := other.came(); len(got) != 0 {
		t.Errorf("another server was asked: %+v", got)
	}
	a.will(says(401, `{"error":"sign in first"}`))
	t.Setenv("DELIVERY_KEY", "")
	fails(t, "there is no access key for "+a.URL+". Make one there in Settings, and type: delivery login", "3")
	t.Setenv("DELIVERY_KEY", "dlv_a\nb")
	fails(t, "the access key holds characters that no key has", "3")
	t.Setenv("DELIVERY_KEY", key)
	for address, want := range map[string]string{
		"http://delivery.simgit.io":       "is not https, and anybody on the way could read the access key",
		"http://127.evil.example":         "is not https",
		"http://localhost.evil.example":   "is not https",
		"ftp://delivery.simgit.io":        "is not the address of a server",
		"https://a@delivery.simgit.io":    "is not the address of a server",
		"https://delivery.simgit.io/api":  "is not the address of a server",
		"https://delivery.simgit.io:port": "is not the address of a server",
	} {
		t.Setenv("DELIVERY_SERVER", address)
		fails(t, want, "3")
	}
}

func TestTheMarketsAndTheCommandsOfTheCompany(t *testing.T) {
	a, city := connected(t)
	a.will(ok(`[{"id":"7","kind":"van","lowest_bid":12000}]`), ok("[]"), ok(`{"accepted":true,"price":12000}`), ok(`{"accepted":true,"command_id":"5"}`),
		ok(`[{"id":"1","interest":100}]`))
	offer, there := city.Markets.CarOffer("7")
	if !there || offer.Kind != "van" || offer.LowestBid != 12000 {
		t.Errorf("the offer is %+v", offer)
	}
	if _, there := city.Markets.CarOffer("7"); there {
		t.Error("the offer is there after it was sold")
	}
	if can := city.Me.CanBid(offer.ID, offer.LowestBid); !can.Accepted || can.Price != 12000 {
		t.Errorf("it can %+v", can)
	}
	if answer := city.Me.Bid(offer.ID, 12000, delivery.Reason("a cheap one")); answer != (delivery.Answer{Accepted: true, CommandID: "5"}) {
		t.Errorf("the answer is %+v", answer)
	}
	if all := city.Markets.Loans(); len(all) != 1 || all[0].Interest != 100 {
		t.Errorf("the market of loans has %+v", all)
	}
	got := a.came()
	if last := got[len(got)-2]; !strings.Contains(last.body, `"name":"bid"`) || !strings.Contains(last.body, `"amount":12000`) || !strings.Contains(last.body, `"reason":"a cheap one"`) {
		t.Errorf("the game was sent %+v", last)
	}
}

func TestTheNamesAreTheSameAsInside(t *testing.T) {
	a, city := connected(t)
	me := ok(`{"company":"1","cash":500,"cars":[{"id":"1","place":"4"},{"id":"2","road":"r1"}]}`)
	a.will(me, me, ok(`{"accepted":true,"command_id":"77","sender_id":"x"}`), ok(`{"accepted":false,"code":"no_route"}`), ok(`{"accepted":true,"ticks":3}`),
		ok("150"), ok(aCity), ok(`{"roads":[{"id":"r1","length":5}]}`), ok("[]"),
		ok("{}"), ok(`{"name":"plan","value":"6","written_by":"ui","tick":1}`), says(404, `{"error":"nothing","code":"unknown"}`),
		ok(`[{"id":"7","repository":"ana-k/cars","state":"running"}]`), ok("{}"), ok(`{"accepted":false,"why":"no main.go"}`), ok(`[{"city":"3","name":"Riverton"}]`))
	if cash := city.Me.Cash(); cash != 500 {
		t.Errorf("the cash is %d", cash)
	}
	car, _ := city.Me.Car("1")
	if answer := car.GoTo("12", delivery.Reason("the nearest storage")); answer != (delivery.Answer{Accepted: true, CommandID: "77"}) {
		t.Errorf("the answer is %+v", answer)
	}
	if answer := car.Halt(); answer != (delivery.Answer{Code: delivery.CodeNoRoute}) {
		t.Errorf("the answer is %+v", answer)
	}
	if can := car.CanGoTo("12"); can.Ticks != 3 {
		t.Errorf("it can %+v", can)
	}
	var cars []delivery.MyCar
	if n, tick, length := city.RouteLength("1", "2"), city.Tick(), city.Map().Roads[0].Length; n != 150 || tick != 9 || length != 5 {
		t.Errorf("it reads %d, %d, %d", n, tick, length)
	}
	city.Read("me.cars", &cars)
	city.Memory.Set("plan", 6)
	if plan, there := city.Memory.Get("plan"); plan != "6" || !there {
		t.Errorf("the plan is %q", plan)
	}
	if _, there := city.Memory.Get("nothing"); there {
		t.Error("nothing is there")
	}
	if all := city.CodeStatus(); all[0].Repository != "ana-k/cars" {
		t.Errorf("the programs are %+v", all)
	}
	city.RestartCode(delivery.Repository("ana-k/cars"))
	if check := city.CheckCode([]delivery.CodeFile{{Name: "a.go", Text: ""}}, delivery.Language("go")); check.Why != "no main.go" {
		t.Errorf("the check says %+v", check)
	}
	if all := city.Cities(); all[0].Name != "Riverton" {
		t.Errorf("the cities are %+v", all)
	}
	ids := map[string]bool{}
	var got []string
	for _, one := range a.came() {
		got = append(got, strings.TrimSpace(strings.TrimPrefix(one.line, "GET ")+" "+one.body))
		if posts := strings.HasPrefix(one.line, "POST"); posts != (one.sender != "") || ids[one.sender] && posts {
			t.Errorf("the sender of %s is %q", one.line, one.sender)
		}
		ids[one.sender] = true
	}
	in := "/api/cities/3/"
	want := []string{in + "data/me", in + "data/me", "POST " + in + `commands {"name":"car.go_to","params":{"car":"1","place":"12","reason":"the nearest storage"}}`,
		"POST " + in + `commands {"name":"car.halt","params":{"car":"1"}}`, "POST " + in + `operations/can {"command":{"name":"car.go_to","params":{"car":"1","place":"12"}}}`,
		"POST " + in + `operations/city.route_length {"a":"1","b":"2"}`, in + "data/city", in + "data/city.map", in + "data/me.cars",
		"POST " + in + `operations/memory_write {"name":"plan","value":"6"}`, "POST " + in + `operations/memory_read {"name":"plan"}`, "POST " + in + `operations/memory_read {"name":"nothing"}`,
		"POST " + in + "operations/code_status {}", "POST " + in + `operations/restart_code {"repository":"ana-k/cars"}`,
		"POST " + in + `operations/check_code {"files":[{"name":"a.go","text":""}],"language":"go"}`, "/api/cities"}
	if !slices.Equal(got, want) {
		t.Errorf("it asked\n%s\nand not\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestWhatChanged(t *testing.T) {
	a, city := connected(t)
	a.will(ok(`{"newest":12,"ticks":[{"tick":11,"events":[{"name":"idle","car":"1","why":"arrived"}],"positions":[]},{"tick":12,"events":[{"name":"fuel_below","car":"2"}],"positions":[]}]}`),
		ok(`{"newest":12,"ticks":[]}`), ok(`{"newest":900,"ticks":[]}`))
	changed := city.Changes(10)
	if want := []delivery.Event{{Name: "idle", Car: "1", Why: "arrived"}, {Name: "fuel_below", Car: "2"}}; changed.Tick != 12 || !reflect.DeepEqual(changed.Events, want) || len(changed.Ticks) != 2 {
		t.Errorf("it changed %+v", changed)
	}
	if changed := city.Changes(changed.Tick); changed.Tick != 12 || len(changed.Events) != 0 {
		t.Errorf("it changed %+v", changed)
	}
	if changed := city.OwnChanges(changed.Tick); changed.Tick != 900 || len(changed.Events) != 0 {
		t.Errorf("for the own company it changed %+v", changed)
	}
	if got := a.lines(); !slices.Equal(got, []string{"GET /api/cities/3/changes?since=10", "GET /api/cities/3/changes?since=12", "GET /api/cities/3/changes?since=12&own=true"}) {
		t.Errorf("it asked %v", got)
	}
}

func TestTheGameSaysNo(t *testing.T) {
	a, city := connected(t)
	a.will(says(409, `{"error":"there is no program to start","code":"no_program"}`), says(403, `{"error":"this key is no longer valid"}`), says(400, "{}"), ok(`"nine"`))
	if e := wrong(t, delivery.Try(func() { city.RestartCode() }), "there is no program to start"); e.Code != delivery.CodeNoProgram {
		t.Errorf("the code is %q", e.Code)
	}
	wrong(t, delivery.Try(func() { city.Tick() }), "this key is no longer valid")
	wrong(t, delivery.Try(func() { city.Tick() }), "answered with the status 400 and no reason")
	wrong(t, delivery.Try(func() { city.Tick() }), "cannot be read")
	if n := len(a.came()); n != 4 {
		t.Errorf("%d requests went out", n)
	}
}

// TestALibraryThatDoesNotFit: the library says who it is with every request, and tells what the game says
// about it at once.
func TestALibraryThatDoesNotFit(t *testing.T) {
	a, city := connected(t)
	for _, code := range []string{"tool_too_old", "tool_too_new"} {
		no := says(400, `{"error":"update the library","code":"`+code+`"}`)
		a.will(no, no, no)
		_, err := delivery.OutsideQuick("3", time.Minute)
		if e := wrong(t, err, "update the library"); e.Code != code {
			t.Errorf("at the start the code is %q, and %q was said", e.Code, code)
		}
		for _, do := range []func(){func() { city.RestartCode() }, func() { city.Tick() }} {
			if e := wrong(t, delivery.Try(do), "update the library"); e.Code != code {
				t.Errorf("the code is %q, and %q was said", e.Code, code)
			}
		}
		came := a.came()
		if len(came) != 3 {
			t.Errorf("%d requests went out", len(came))
		}
		for _, one := range came {
			if want := fmt.Sprintf("go %d", deliveryapi.APIVersion); one.tool != want {
				t.Errorf("%s says %q, not %q", one.line, one.tool, want)
			}
		}
	}
}

// TestANoAfterALostAnswer: the answer of a command got lost, and then the game is a newer one, or the key is not
// valid any more. What became of the command is not known. Any other no is the answer to the command itself.
func TestANoAfterALostAnswer(t *testing.T) {
	a, city := connected(t)
	const unknown = "Whether the game did it all the same is not known"
	for _, c := range []struct {
		status      int
		error, code string
		known       bool
	}{{400, "update the library", "tool_too_old", false}, {403, "this key is no longer valid", "", false}, {409, "there is no program to start", "no_program", true}} {
		no := says(c.status, `{"error":"`+c.error+`","code":"`+c.code+`"}`)
		a.will(hangsUp, no, says(429, `{"error":"too many"}`), no)
		for _, known := range []bool{c.known, true} {
			if e := wrong(t, delivery.Try(func() { city.RestartCode() }), c.error); e.Code != c.code || strings.HasSuffix(e.Text, unknown) == known {
				t.Errorf("the code is %q, and it says %q", e.Code, e.Text)
			}
		}
	}
	a.will(hangsUp, says(400, `{"error":"update the library","code":"tool_too_old"}`))
	if e := wrong(t, delivery.Try(func() { city.Tick() }), "update the library"); strings.Contains(e.Text, unknown) {
		t.Errorf("a question does nothing, and it says %q", e.Text) // so nothing is unknown
	}
}

// TestALostAnswer: the same request goes out again, with the same sender's id, until the server is back.
func TestALostAnswer(t *testing.T) {
	a, city := connected(t)
	page := func(w http.ResponseWriter) { w.WriteHeader(502); _, _ = io.WriteString(w, "<html>Bad Gateway</html>") }
	cut := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, `{"accepted"`)
	}
	a.will(hangsUp, page, says(503, `{"error":"the database is away"}`), says(429, `{"error":"too many"}`), cut, ok("{}"))
	city.Memory.Set("plan", "north")
	senders := map[string]bool{}
	got := a.came()
	for _, one := range got {
		senders[one.sender] = true
	}
	if len(got) != 6 || len(senders) != 1 {
		t.Errorf("it asked %+v", got)
	}
	a.will(page, ok(aCity))
	if tick := city.Tick(); tick != 9 {
		t.Errorf("the tick is %d", tick)
	}
}

func TestAServerThatDoesNotComeBack(t *testing.T) {
	a := alone(t)
	a.will(ok(aCity))
	city, err := delivery.OutsideQuick("3", 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	wrong(t, delivery.Try(func() { city.Memory.Set("plan", 1) }), "nobody expected this request. Whether the game did it all the same is not known")
	a.Close()
	if e := wrong(t, delivery.Try(func() { city.Memory.Set("plan", 1) }), a.URL+" does not answer: "); strings.Contains(e.Text, "not known") {
		t.Errorf("nothing was sent, and it says %s", e)
	}
	begun := time.Now()
	fails(t, "does not answer", "3") // the first question goes out once
	if time.Since(begun) > 5*time.Second {
		t.Error("the player waits for a server that is not there")
	}
}

func TestAGoroutineCommandsWhileAnotherOneWaits(t *testing.T) {
	a, city := connected(t)
	goOn, waits := make(chan struct{}), make(chan int, 1)
	a.will(func(w http.ResponseWriter) { <-goOn; ok(`{"newest":1,"ticks":[]}`)(w) })
	go func() { waits <- city.Changes(1).Tick }()
	for begun := time.Now(); len(a.came()) == 0; time.Sleep(time.Millisecond) {
		if time.Since(begun) > 10*time.Second {
			t.Fatal("it does not ask")
		}
	}
	a.will(ok("{}"))
	city.Memory.Set("plan", "north")
	close(goOn)
	if tick := soon(t, waits, "the question has no answer"); tick != 1 {
		t.Errorf("the tick is %d", tick)
	}
}

// TestNoEventComesOutside: the type of a city has no On, and the way to the game says why.
func TestNoEventComesOutside(t *testing.T) {
	_, city := connected(t)
	if _, there := reflect.TypeOf(city).Elem().FieldByName("On"); there {
		t.Error("a city outside takes handlers")
	}
	if text, err := json.Marshal(city.Me); err != nil || strings.Contains(string(text)+fmt.Sprintf("%v", city.Me), key) {
		t.Errorf("the company shows %s, %v", text, err)
	}
}
