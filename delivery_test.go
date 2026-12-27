package delivery_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	delivery "github.com/oduvan/simgit-delivery-go"
)

// object is one message, as it is on the line.
type object = map[string]any

// server is a made-up game at the other end of the line.
type server struct {
	t       *testing.T
	listens net.Listener
	address string
	secret  string // on a port, the first line has to be this
	conn    net.Conn
	reader  *bufio.Reader
}

func listen(t *testing.T, network string) *server {
	t.Helper()
	s := &server{t: t}
	var err error
	if network == "tcp" {
		s.secret = "a-secret-that-nobody-may-see"
		if s.listens, err = net.Listen("tcp", "127.0.0.1:0"); err == nil {
			s.address = "tcp://" + s.listens.Addr().String() + "/" + s.secret
		}
	} else {
		folder, wrong := os.MkdirTemp("", "dlv") // the path of a socket must be short
		if wrong != nil {
			t.Fatal(wrong)
		}
		t.Cleanup(func() { _ = os.RemoveAll(folder) })
		s.address = filepath.Join(folder, "s")
		s.listens, err = net.Listen("unix", s.address)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = s.listens.Close()
		if s.conn != nil {
			_ = s.conn.Close()
		}
	})
	return s
}

// accept waits for the program, and says hello.
func (s *server) accept() {
	s.t.Helper()
	conn, err := s.listens.Accept()
	if err != nil {
		s.t.Fatal(err)
	}
	s.conn, s.reader = conn, bufio.NewReader(conn)
	if s.secret != "" {
		if first, _ := s.reader.ReadString('\n'); first != s.secret+"\n" {
			s.t.Errorf("the first line is %q", first)
		}
	}
	s.send(object{"type": "hello", "company": "c1", "repository": "ana-k/cars", "city": "3", "tick": 8})
}

func (s *server) send(m object) {
	text, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	if _, err := s.conn.Write(append(text, '\n')); err != nil {
		s.t.Errorf("the game cannot send: %v", err)
	}
}

func (s *server) receive() object {
	s.t.Helper()
	_ = s.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	text, err := s.reader.ReadBytes('\n')
	if err != nil {
		s.t.Fatalf("the program sends nothing: %v", err)
	}
	var m object
	if err := json.Unmarshal(text, &m); err != nil {
		s.t.Fatalf("it sent %q", text)
	}
	return m
}

// gets checks the next message: every field that is wanted, and nothing about the others.
func (s *server) gets(want object) object {
	s.t.Helper()
	got := s.receive()
	for name, value := range want {
		text, _ := json.Marshal(value)
		var plain any
		_ = json.Unmarshal(text, &plain)
		if !reflect.DeepEqual(got[name], plain) {
			s.t.Errorf("%s is %v and not %v, in %v", name, got[name], plain, got)
		}
	}
	return got
}

func (s *server) event(number int, name string, more object) {
	event := object{"name": name}
	for k, v := range more {
		event[k] = v
	}
	s.send(object{"type": "event", "number": number, "tick": 9, "event": event})
}

func (s *server) answer(to, with object) {
	m := object{"type": "answer", "id": to["id"]}
	for k, v := range with {
		m[k] = v
	}
	s.send(m)
}

// quiet checks that nothing comes for a moment.
func (s *server) quiet() {
	s.t.Helper()
	_ = s.conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	if b, err := s.reader.Peek(1); err == nil {
		s.t.Errorf("something came: %q", b)
	}
}

// buffer is written by one goroutine and read by another one.
type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// world is a program and its game.
type world struct {
	*server
	*delivery.Inside
	printed *buffer
	exits   chan int
	done    chan struct{} // Run is back
}

// both runs a test over each kind of line.
func both(t *testing.T, test func(t *testing.T, w *world)) {
	for _, network := range []string{"unix", "tcp"} {
		t.Run(network, func(t *testing.T) { test(t, newWorld(t, network)) })
	}
}

func newWorld(t *testing.T, network string) *world {
	w := &world{server: listen(t, network), printed: &buffer{}, exits: make(chan int, 9), done: make(chan struct{})}
	w.Inside = delivery.NewInside(w.address, w.printed, func(status int) {
		w.exits <- status
		runtime.Goexit()
	})
	return w
}

// start runs the program up to its ready.
func (w *world) start(events ...object) {
	w.t.Helper()
	go func() {
		defer close(w.done)
		w.Run()
	}()
	w.accept()
	ready := w.gets(object{"type": "ready"})
	if len(events) > 0 {
		text, _ := json.Marshal(events)
		var plain any
		_ = json.Unmarshal(text, &plain)
		if !reflect.DeepEqual(ready["events"], plain) {
			w.t.Errorf("it wants %v and not %v", ready["events"], plain)
		}
	}
}

// ends closes the line, and waits until Run is back.
func (w *world) ends() {
	w.t.Helper()
	_ = w.conn.Close()
	soon(w.t, w.done, "Run does not come back")
}

func soon[T any](t *testing.T, c <-chan T, why string) (got T) {
	t.Helper()
	select {
	case got = <-c:
	case <-time.After(10 * time.Second):
		t.Fatal(why)
	}
	return got
}

var twoCars = object{"value": object{"company": "c1", "cash": 500, "cars": []object{{"id": "1", "model": "van"}, {"id": "2", "model": "van"}}}}

// ---------------------------------------------------------------- the hand-out of events

func TestReadyNamesTheEventsOfTheHandlers(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		w.On.FuelBelow(20, func(delivery.FuelBelowEvent) {})
		w.On.Idle(func(delivery.IdleEvent) {})
		w.On.FuelBelow(30, func(delivery.FuelBelowEvent) {})
		w.start(object{"name": "fuel_below", "limit": 20}, object{"name": "idle"}, object{"name": "fuel_below", "limit": 30})
		w.ends()
	})
}

func TestSeveralLimitsForOneEvent(t *testing.T) {
	w := newWorld(t, "unix")
	var got []string
	w.On.FuelBelow(20000, func(e delivery.FuelBelowEvent) { got = append(got, fmt.Sprint("low ", e.Fuel)) })
	w.On.FuelBelow(5000, func(e delivery.FuelBelowEvent) { got = append(got, fmt.Sprint("very low ", e.Fuel)) })
	w.start()
	w.event(1, "fuel_below", object{"x": 20000, "car": "1", "fuel": 19000})
	w.gets(object{"type": "done", "number": 1})
	w.event(2, "fuel_below", object{"x": 5000, "car": "1", "fuel": 4000})
	w.gets(object{"type": "done", "number": 2})
	w.ends()
	if want := []string{"low 19000", "very low 4000"}; !slices.Equal(got, want) {
		t.Errorf("it got %v", got)
	}
}

func TestAHandlerThatWouldNeverBeCalled(t *testing.T) {
	w := newWorld(t, "unix")
	w.On.Idle(func(delivery.IdleEvent) {})
	w.On.FuelBelow(5, func(delivery.FuelBelowEvent) {})
	for want, register := range map[string]func(){
		"there are two handlers for the event idle. Only":                         func() { w.On.Idle(func(delivery.IdleEvent) {}) },
		"there are two handlers for the event fuel_below with the limit 5. Only":  func() { w.On.FuelBelow(5, func(delivery.FuelBelowEvent) {}) },
		"the limit of the event fuel_below has to be 1 or more, because it comes": func() { w.On.FuelBelow(0, func(delivery.FuelBelowEvent) {}) },
		"the limit of the event service_below has to be 1 or more":                func() { w.On.ServiceBelow(-5, func(delivery.ServiceBelowEvent) {}) },
	} {
		if err := delivery.Try(register); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("it says %v and not %q", err, want)
		}
	}
	w.start(object{"name": "idle"}, object{"name": "fuel_below", "limit": 5})
	w.ends()
}

func TestTheGameDoesNotTakeTheEvents(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		w.On.Idle(func(delivery.IdleEvent) {})
		go w.Run()
		w.accept()
		w.answer(w.gets(object{"type": "ready"}), object{"error": "a program can ask for 100 events"})
		w.gets(object{"type": "error", "ends": true, "error": "the game does not start this program: a program can ask for 100 events"})
		if status := soon(t, w.exits, "it does not end"); status != 1 {
			t.Errorf("it ends with %d", status)
		}
		if got := w.printed.String(); got != "the game does not start this program: a program can ask for 100 events\n" {
			t.Errorf("it prints %q", got)
		}
	})
}

func TestOneHandlerAtATime(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		var order []string
		w.On.Idle(func(e delivery.IdleEvent) {
			order = append(order, "begins "+e.Car)
			w.Me.Cash()
			order = append(order, "ends "+e.Car)
		})
		w.start()
		w.event(1, "idle", object{"car": "1", "why": "arrived"})
		read := w.gets(object{"type": "read", "name": "me"})
		w.event(2, "idle", object{"car": "2"}) // while the first one waits
		w.quiet()
		w.answer(read, twoCars)
		w.gets(object{"type": "done", "number": 1})
		w.answer(w.gets(object{"type": "read"}), twoCars)
		w.gets(object{"type": "done", "number": 2})
		w.ends()
		if want := []string{"begins 1", "ends 1", "begins 2", "ends 2"}; !slices.Equal(order, want) {
			t.Errorf("the order is %v", order)
		}
	})
}

func TestAnEventBringsItsFields(t *testing.T) {
	w := newWorld(t, "unix")
	got := make(chan any, 9)
	w.On.FuelBelow(20, func(e delivery.FuelBelowEvent) { got <- e })
	w.On.Started(func(e delivery.StartedEvent) { got <- e })
	w.start()
	w.event(1, "fuel_below", object{"x": 20, "car": "4", "fuel": 19, "more": "that a newer game knows"})
	w.event(2, "started", object{"version": 3, "why": "push"})
	w.event(3, "nobody_wants_this", nil)
	for n := 1; n <= 3; n++ {
		w.gets(object{"type": "done", "number": n})
	}
	w.ends()
	if e := <-got; e != (delivery.FuelBelowEvent{X: 20, Car: "4", Fuel: 19}) {
		t.Errorf("the event is %+v", e)
	}
	if e := <-got; e != (delivery.StartedEvent{Version: 3, Why: "push"}) {
		t.Errorf("the event is %+v", e)
	}
}

func TestAHandlerIsRegisteredBeforeRun(t *testing.T) {
	w := newWorld(t, "unix")
	var second bool
	w.On.Idle(func(delivery.IdleEvent) {
		w.On.Idle(func(delivery.IdleEvent) { second = true }) // another one for the same event is fine
		w.On.Started(func(delivery.StartedEvent) {})
	})
	w.start()
	w.event(1, "idle", nil)
	if e := w.gets(object{"type": "error", "number": 1}); !strings.Contains(e["error"].(string), "the event started has to be there before delivery.Run") {
		t.Errorf("it says %v", e)
	}
	w.gets(object{"type": "done", "number": 1})
	w.event(2, "idle", nil)
	w.gets(object{"type": "done", "number": 2})
	w.ends()
	if !second {
		t.Error("the new handler was not called")
	}
}

func TestAHandlerThatIsNone(t *testing.T) {
	w := newWorld(t, "unix")
	for event, register := range map[string]func(){"idle": func() { w.On.Idle(nil) }, "fuel_below": func() { w.On.FuelBelow(5, nil) }} {
		if err := delivery.Try(register); err == nil || !strings.Contains(err.Error(), "a handler for the event "+event+" has to be a function") {
			t.Errorf("%s: it says %v", event, err)
		}
	}
}

// ---------------------------------------------------------------- reading

func TestReadsAreKeptWithinOneHandler(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		var cash []int
		w.On.Idle(func(e delivery.IdleEvent) {
			car, there := w.Me.Car(e.Car)
			if !there || car.ID != "1" {
				t.Errorf("the car is %+v, %v", car, there)
			}
			if _, there := w.Me.Car("7"); there {
				t.Error("there is a car 7")
			}
			car.Halt() // a command does not clear what was read
			var me delivery.MeData
			w.Read("me", &me)
			var raw json.RawMessage
			w.Read("me", &raw)
			if !strings.Contains(string(raw), `"cash"`) {
				t.Errorf("the same data in another type is %s", raw)
			}
			cash = append(cash, w.Me.Cash(), me.Cash)
		})
		w.start()
		for n := 1; n <= 2; n++ {
			w.event(n, "idle", object{"car": "1"})
			w.answer(w.gets(object{"type": "read", "name": "me"}), object{"value": object{"cash": 500 * n, "cars": []object{{"id": "1"}}}})
			w.answer(w.gets(object{"type": "command"}), object{"accepted": true, "command_id": "9"})
			w.gets(object{"type": "done", "number": n})
		}
		w.ends()
		if !slices.Equal(cash, []int{500, 500, 1000, 1000}) {
			t.Errorf("the cash is %v", cash)
		}
	})
}

func TestNothingIsKeptOutsideOfAHandler(t *testing.T) {
	w := newWorld(t, "unix")
	both := make(chan [2]int, 1)
	w.On.Idle(func(delivery.IdleEvent) {
		w.Me.Cash()
		go func() { both <- [2]int{w.Me.Cash(), w.Me.Cash()} }()
		w.Memory.Set("the handler", "goes on")
	})
	w.start()
	w.event(1, "idle", nil)
	w.answer(w.gets(object{"type": "read"}), object{"value": object{"cash": 1}})
	next := 2
	for range 4 { // in any order: two reads of the goroutine, the handler's own message, and its end
		switch m := w.receive(); m["type"] {
		case "read":
			w.answer(m, object{"value": object{"cash": next}})
			next++
		case "done":
		default:
			w.answer(m, object{"value": object{}})
		}
	}
	if got := soon(t, both, "the goroutine reads nothing"); got != [2]int{2, 3} {
		t.Errorf("it reads %v", got)
	}
	w.ends()
}

func TestWhatIsLeftOutIsEmpty(t *testing.T) {
	w := newWorld(t, "unix")
	w.On.Idle(func(delivery.IdleEvent) {
		car, _ := w.Me.Car("1")
		if car.Place != "" || car.Road != "r1" {
			t.Errorf("the car is %+v", car.MyCar)
		}
	})
	w.start()
	w.event(1, "idle", nil)
	w.answer(w.receive(), object{"value": object{"cars": []object{{"id": "1", "road": "r1", "place": nil}}}})
	w.gets(object{"type": "done"})
	w.ends()
}

func TestReadIntoSomethingElse(t *testing.T) {
	w := newWorld(t, "unix")
	w.On.Idle(func(delivery.IdleEvent) {
		var m struct{ Roads int }
		for _, into := range []any{nil, m, (*int)(nil), &m} {
			if err := delivery.Try(func() { w.Read("city.map", into) }); err == nil || !strings.HasPrefix(err.Error(), "city.map cannot be read") {
				t.Errorf("into %T it says %v", into, err)
			}
		}
	})
	w.start()
	w.event(1, "idle", nil)
	w.answer(w.gets(object{"type": "read", "name": "city.map"}), object{"value": object{"roads": []object{}}})
	w.gets(object{"type": "done"})
	w.ends()
}

// ---------------------------------------------------------------- commands and operations

func TestACommandCarriesItsReasonItsFileAndItsLine(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		var answers []delivery.Answer
		_, _, line, _ := runtime.Caller(0)
		w.On.Idle(func(delivery.IdleEvent) {
			car, _ := w.Me.Car("1")
			answers = append(answers, car.GoTo("12", delivery.Reason("the nearest storage")))
			answers = append(answers, car.Refuel(delivery.Amount(30)))
		})
		w.start()
		w.event(1, "idle", nil)
		w.answer(w.receive(), twoCars)
		w.answer(w.gets(object{"type": "command", "name": "car.go_to", "file": "delivery_test.go", "line": line + 3,
			"params": object{"car": "1", "place": "12", "reason": "the nearest storage"}}), object{"accepted": true, "command_id": "77"})
		w.answer(w.gets(object{"type": "command", "name": "car.refuel", "line": line + 4, "params": object{"car": "1", "amount": 30}}),
			object{"accepted": false, "code": "wrong_place"})
		w.gets(object{"type": "done"})
		w.ends()
		if answers[0] != (delivery.Answer{Accepted: true, CommandID: "77"}) || answers[0].Refused() {
			t.Errorf("the first answer is %+v", answers[0])
		}
		if answers[1] != (delivery.Answer{Code: delivery.CodeWrongPlace}) || !answers[1].Refused() {
			t.Errorf("the second answer is %+v", answers[1])
		}
	})
}

func TestDrivers(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		w.On.Idle(func(delivery.IdleEvent) {
			var spare delivery.Driver
			for _, one := range w.Me.Drivers() {
				if one.Car == "" {
					spare = one
				}
			}
			if spare.Name != "Milan" || spare.CanAssign("2").SpeedNow != 12 {
				t.Errorf("the spare driver is %+v", spare)
			}
			spare.Assign("2", delivery.Reason("faster"))
			if old, there := w.Me.Driver("1"); !there || old.Salary != 10 || old.Dismiss().Code != delivery.CodeStarting {
				t.Errorf("the old driver is %+v, %v", old, there)
			}
			if _, there := w.Me.Driver("3"); there {
				t.Error("there is a driver 3")
			}
		})
		w.start()
		w.event(1, "idle", nil)
		w.answer(w.receive(), object{"value": object{"drivers": []object{{"id": "1", "name": "Ana", "car": "2", "starting": true, "salary": 10}, {"id": "7", "name": "Milan", "salary": 14}}}})
		w.answer(w.gets(object{"name": "can", "params": object{"command": object{"name": "driver.assign", "params": object{"driver": "7", "car": "2"}}}}),
			object{"value": object{"tick": 9, "accepted": true, "speed_now": 12}})
		w.answer(w.gets(object{"type": "command", "name": "driver.assign", "params": object{"driver": "7", "car": "2", "reason": "faster"}}), object{"accepted": true, "command_id": "1"})
		w.answer(w.gets(object{"type": "command", "name": "driver.dismiss", "params": object{"driver": "1"}}), object{"accepted": false, "code": "starting"})
		w.gets(object{"type": "done"})
		w.ends()
	})
}

// TestWhatAnswersAnEvent: everything a handler sends names the event it was called for. What another goroutine sends,
// also while a handler works, and what main sends before Run, names none.
func TestWhatAnswersAnEvent(t *testing.T) {
	w := newWorld(t, "unix")
	w.On.Idle(func(delivery.IdleEvent) {
		w.Memory.Set("plan", "north")
		car, _ := w.Me.Car("1")
		car.Halt()
		beside := make(chan struct{})
		go func() { defer close(beside); w.Log("from a goroutine") }()
		<-beside
	})
	go func() {
		defer close(w.done)
		w.Log("from main")
		w.Run()
	}()
	w.accept()
	sent := func(name string, number any) {
		t.Helper()
		m := w.receive()
		if m["name"] != name || m["number"] != number {
			t.Errorf("it sends %v, and not %s for the event %v", m, name, number)
		}
		switch m["type"] {
		case "read":
			w.answer(m, twoCars)
		case "command":
			w.answer(m, object{"accepted": true, "command_id": "1"})
		default:
			w.answer(m, object{"value": object{}})
		}
	}
	sent("log", nil)
	w.gets(object{"type": "ready"})
	w.event(8, "idle", nil)
	sent("memory_write", 8.0)
	sent("me", nil) // a read decides nothing
	sent("car.halt", 8.0)
	sent("log", nil)
	w.gets(object{"type": "done", "number": 8})
	w.ends()
}

// TestACarThatIsNotThere: who does not ask whether there is one gets the answer of the game, and no crash.
func TestACarThatIsNotThere(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		w.On.Idle(func(delivery.IdleEvent) {
			car, _ := w.Me.Car("99")
			if answer := car.GoTo("12"); answer.Code != delivery.CodeUnknown {
				t.Errorf("the answer is %+v", answer)
			}
		})
		w.start()
		w.event(1, "idle", nil)
		w.answer(w.receive(), twoCars)
		w.answer(w.gets(object{"type": "command", "name": "car.go_to", "params": object{"car": "99", "place": "12"}}), object{"accepted": false, "code": "unknown"})
		w.gets(object{"type": "done"})
		w.ends()
	})
}

// TestTheLineOfAnIndirectCall: a call that goes through the standard library, a value of a method, or a
// goroutine still has the line of the player.
func TestTheLineOfAnIndirectCall(t *testing.T) {
	w := newWorld(t, "unix")
	var lines []int
	here := func() {
		_, _, line, _ := runtime.Caller(1)
		lines = append(lines, line)
	}
	w.On.Idle(func(delivery.IdleEvent) {
		car, _ := w.Me.Car("1")
		here()
		_ = slices.ContainsFunc([]string{"3"}, func(place string) bool { return car.GoTo(place).Accepted }) // one line below
		halt := car.Halt
		here()
		halt()
	})
	w.start()
	w.event(1, "idle", nil)
	w.answer(w.receive(), twoCars)
	first := w.receive()
	w.answer(first, object{"accepted": true})
	second := w.receive()
	w.answer(second, object{"accepted": true})
	w.gets(object{"type": "done"})
	w.ends()
	for i, m := range []object{first, second} {
		if m["file"] != "delivery_test.go" || m["line"] != float64(lines[i]+1) {
			t.Errorf("command %d comes from %v, line %v, and not from line %d", i+1, m["file"], m["line"], lines[i]+1)
		}
	}
}

func TestCanAsksWithoutSending(t *testing.T) {
	w := newWorld(t, "unix")
	w.On.Idle(func(delivery.IdleEvent) {
		car, _ := w.Me.Car("1")
		if can := car.CanGoTo("12", delivery.Reason("nobody reads it")); !can.Accepted || can.RouteLength != 150 || can.Ticks != 3 {
			t.Errorf("it can %+v", can)
		}
	})
	w.start()
	w.event(1, "idle", nil)
	w.answer(w.receive(), twoCars)
	w.answer(w.gets(object{"type": "operation", "name": "can", "params": object{"command": object{"name": "car.go_to", "params": object{"car": "1", "place": "12"}}}}),
		object{"value": object{"accepted": true, "route_length": 150, "ticks": 3}})
	w.gets(object{"type": "done"})
	w.ends()
}

func TestTheMemoryTheCityAndTheLog(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		w.On.Idle(func(delivery.IdleEvent) {
			w.Memory.Set("plan", "north")
			w.Memory.Set("bid", 6000)
			if plan, there := w.Memory.Get("plan"); plan != "north" || !there {
				t.Errorf("the plan is %q, %v", plan, there)
			}
			if plan, there := w.Memory.Get("nothing"); plan != "" || there {
				t.Errorf("nothing is %q, %v", plan, there)
			}
			if err := delivery.Try(func() { w.Memory.Get("plan") }); err == nil || err.Error() != "the database is away" {
				t.Errorf("without a database it says %v", err)
			}
			w.Memory.Remove("plan")
			if n := w.City.RouteLength("1", "2"); n != 150 {
				t.Errorf("the route is %d", n)
			}
			w.Log("car", 3, "is free")
			if all := w.Cities(); len(all) != 1 || all[0].Name != "Riverton" {
				t.Errorf("the cities are %+v", all)
			}
		})
		w.start()
		w.event(1, "idle", nil)
		none := object{"value": object{}}
		w.answer(w.gets(object{"name": "memory_write", "params": object{"name": "plan", "value": "north"}}), none)
		w.answer(w.gets(object{"name": "memory_write", "params": object{"name": "bid", "value": "6000"}}), none)
		w.answer(w.gets(object{"name": "memory_read", "params": object{"name": "plan"}}), object{"value": object{"name": "plan", "value": "north", "written_by": "ui", "tick": 9}})
		w.answer(w.receive(), object{"error": "the memory has no value with that name", "code": "unknown"})
		w.answer(w.receive(), object{"error": "the database is away"})
		w.answer(w.gets(object{"name": "memory_remove", "params": object{"name": "plan"}}), none)
		w.answer(w.gets(object{"name": "city.route_length", "params": object{"a": "1", "b": "2"}}), object{"value": 150})
		w.answer(w.gets(object{"name": "log", "params": object{"text": "car 3 is free"}}), none)
		w.answer(w.gets(object{"name": "cities"}), object{"value": []object{{"city": "3", "name": "Riverton"}}})
		w.gets(object{"type": "done"})
		w.ends()
		if out := w.printed.String(); out != "" {
			t.Errorf("it printed %q", out)
		}
	})
}

// TestTheIdsOfTwoRunsDiffer, or the server would take a new command for one it already has.
func TestTheIdsOfTwoRunsDiffer(t *testing.T) {
	seen := map[string]bool{}
	for range 2 {
		w := newWorld(t, "unix")
		w.On.Idle(func(delivery.IdleEvent) { w.City.Tick(); w.Me.Cash() })
		w.start()
		w.event(1, "idle", nil)
		for range 2 {
			m := w.receive()
			if id := m["id"].(string); seen[id] {
				t.Errorf("the id %s came twice", id)
			} else {
				seen[id] = true
			}
			w.answer(m, object{"value": object{}})
		}
		w.ends()
	}
}

// TestAnErrorWithoutAnIdEndsTheWait: the server could not read the message far enough to know its id.
func TestAnErrorWithoutAnIdEndsTheWait(t *testing.T) {
	w := newWorld(t, "unix")
	w.On.Idle(func(delivery.IdleEvent) {
		if err := delivery.Try(func() { w.City.Tick() }); err == nil || err.Error() != "this line is too long" {
			t.Errorf("it says %v", err)
		}
		if tick := w.City.Tick(); tick != 9 { // an answer that nobody waits for is passed over
			t.Errorf("the tick is %d", tick)
		}
	})
	w.start()
	w.event(1, "idle", nil)
	w.receive()
	w.send(object{"type": "answer", "error": "this line is too long"})
	m := w.receive()
	w.answer(object{"id": "of nobody"}, object{"value": object{"tick": 1}})
	w.answer(m, object{"value": object{"tick": 9}})
	w.gets(object{"type": "done"})
	w.ends()
}

// ---------------------------------------------------------------- goroutines of the player's own

func TestOneGoroutineAsksAtATime(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		const many = 20
		got := make(chan string, many)
		w.start()
		for i := range many {
			go func() {
				name := fmt.Sprint(i)
				value, _ := w.Memory.Get(name)
				if value != "value of "+name {
					t.Errorf("%s has the %q", name, value)
				}
				got <- value
			}()
		}
		for range many {
			m := w.gets(object{"name": "memory_read"})
			w.quiet() // the next one waits for this answer
			w.answer(m, object{"value": object{"value": "value of " + m["params"].(object)["name"].(string)}})
		}
		for range many {
			soon(t, got, "a goroutine waits for ever")
		}
		w.ends()
	})
}

func TestAGoroutineAsksWhileRunWaitsForEvents(t *testing.T) {
	w := newWorld(t, "unix")
	events := make(chan string, 1)
	w.On.Idle(func(e delivery.IdleEvent) { events <- e.Car })
	w.start()
	ticks := make(chan int, 1)
	go func() { ticks <- w.City.Tick() }()
	m := w.receive()
	w.event(1, "idle", object{"car": "5"}) // comes while the goroutine waits, and reaches the handler
	if car := soon(t, events, "the event waits for the goroutine"); car != "5" {
		t.Errorf("the car is %q", car)
	}
	w.gets(object{"type": "done"})
	w.answer(m, object{"value": object{"tick": 9}})
	if tick := soon(t, ticks, "the goroutine has no answer"); tick != 9 {
		t.Errorf("the tick is %d", tick)
	}
	w.ends()
}

// TestMainReadsBeforeRun: hello comes at the first need, and main may read and send before Run.
func TestMainReadsBeforeRun(t *testing.T) {
	w := newWorld(t, "unix")
	go func() {
		defer close(w.done)
		if tick := w.City.Tick(); tick != 8 {
			t.Errorf("the tick is %d", tick)
		}
		w.Run()
	}()
	w.accept()
	w.answer(w.gets(object{"type": "read", "name": "city"}), object{"value": object{"tick": 8}})
	w.gets(object{"type": "ready"})
	w.ends()
}

// ---------------------------------------------------------------- the end

// TestTheGameEndsWhileAHandlerWorks: no recover of the player keeps the handler going, and what it deferred
// runs.
func TestTheGameEndsWhileAHandlerWorks(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		deferred := false
		w.On.Idle(func(delivery.IdleEvent) {
			defer func() { deferred = true }()
			func() {
				defer func() { _ = recover() }()
				w.Me.Cash()
			}()
			t.Error("the handler goes on without a game")
		})
		w.start()
		w.event(1, "idle", nil)
		w.receive()
		w.ends()
		if !deferred || w.printed.String() != "" {
			t.Errorf("deferred: %v, printed: %q", deferred, w.printed)
		}
	})
}

func TestTheGameEndsWhileAGoroutineWaits(t *testing.T) {
	w := newWorld(t, "unix")
	w.start()
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		w.City.Tick()
		t.Error("the goroutine goes on without a game")
	}()
	w.receive()
	w.ends()
	soon(t, gone, "a goroutine waits for a game that is over")
	late := make(chan struct{})
	go func() {
		defer close(late)
		w.City.Tick()
		t.Error("something was read after the end")
	}()
	soon(t, late, "a call after the end waits for ever")
}

func TestNoGameAtTheSocket(t *testing.T) {
	closed := listen(t, "tcp")
	_ = closed.listens.Close()
	hangsUp := listen(t, "tcp")
	go func() {
		if conn, err := hangsUp.listens.Accept(); err == nil {
			_ = conn.Close()
		}
	}()
	for address, want := range map[string]string{
		"":                               "DELIVERY_SOCKET is not set: the code container or the runner sets it to the game's socket\n",
		"/nowhere/at/all":                "no game answers at /nowhere/at/all: ",
		closed.address:                   "no game answers at tcp://" + closed.listens.Addr().String() + ": ",
		hangsUp.address:                  "no game answers at tcp://" + hangsUp.listens.Addr().String() + ": it closed the socket\n",
		"tcp://no-port/a-secret-as-well": "no game answers at tcp://no-port: ",
	} {
		var printed buffer
		status := make(chan int, 1)
		p := delivery.NewInside(address, &printed, func(s int) { status <- s; runtime.Goexit() })
		go p.Run()
		if got := soon(t, status, "it does not end"); got != 1 {
			t.Errorf("%s: it ends with %d", address, got)
		}
		if out := printed.String(); !strings.HasPrefix(out, want) || strings.Contains(out, "secret") || strings.Count(out, "\n") != 1 {
			t.Errorf("%s: it prints %q", address, out)
		}
	}
}

func TestAGameThatSaysSomethingElse(t *testing.T) {
	for what, c := range map[string]struct{ send, want string }{
		"no hello":           {`{"type":"event"}`, "did not begin with hello"},
		"no JSON":            {`HTTP/1.1 400 Bad Request`, "does not know: HTTP/1.1"},
		"an unknown message": {`{"type":"hello"}` + "\n" + `{"type":"event","colour":"red"}`, "does not know"},
	} {
		s := listen(t, "unix")
		go func() {
			if conn, err := s.listens.Accept(); err == nil {
				_, _ = io.WriteString(conn, c.send+"\n")
				_, _ = io.Copy(io.Discard, conn)
			}
		}()
		var printed buffer
		status := make(chan int, 9)
		go delivery.NewInside(s.address, &printed, func(n int) { status <- n; runtime.Goexit() }).Run()
		if got := soon(t, status, what+": it does not end"); got != 1 || !strings.Contains(printed.String(), c.want) {
			t.Errorf("%s: it ends with %d and prints %q", what, got, &printed)
		}
	}
}

func TestTry(t *testing.T) {
	if err := delivery.Try(func() {}); err != nil {
		t.Errorf("nothing went wrong, and it says %v", err)
	}
	wrong := &delivery.Error{Text: "the database is away"}
	if err := delivery.Try(func() { panic(wrong) }); !errors.Is(err, wrong) {
		t.Errorf("it says %v", err)
	}
	defer func() {
		if why := recover(); why != "of the player's own" {
			t.Errorf("another panic became %v", why)
		}
	}()
	_ = delivery.Try(func() { panic("of the player's own") })
}
