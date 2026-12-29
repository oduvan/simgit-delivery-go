package delivery

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/oduvan/simgit-delivery-go/internal/deliveryapi"
)

// message is one line that came from the game. The event stays as it came: each handler reads it into the
// shape of its own event.
type message struct {
	deliveryapi.SocketMessage
	Event json.RawMessage `json:"event"`
}

// line is the socket that the server or the runner gives: one line of JSON each way.
type line struct {
	conn    net.Conn
	reader  *bufio.Reader
	sending sync.Mutex // two goroutines must not mix their lines
}

// dial opens the line. The address is the path of a Unix socket. On a machine without one, such as
// Windows, the runner gives tcp://127.0.0.1:<port>/<secret>: a port of this machine, which every program on
// it can reach, so the first line sent there is the secret.
func dial(address string) (*line, error) {
	where, isPort := strings.CutPrefix(address, "tcp://")
	network, secret := "unix", ""
	if isPort {
		network = "tcp"
		where, secret, _ = strings.Cut(where, "/")
	}
	conn, err := net.Dial(network, where)
	if err != nil {
		return nil, err
	}
	if isPort {
		if _, err := io.WriteString(conn, secret+"\n"); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}
	return &line{conn: conn, reader: bufio.NewReader(conn)}, nil
}

// send says whether the message went out. When it did not, the game has closed the line.
func (l *line) send(m deliveryapi.SocketMessage) bool {
	text, err := json.Marshal(m)
	if err != nil {
		panic(fmt.Sprintf("the message %q cannot be written as JSON: %v", m.Type, err))
	}
	l.sending.Lock()
	defer l.sending.Unlock()
	_, err = l.conn.Write(append(text, '\n'))
	return err == nil
}

// receive waits for the next message. Without one the game has closed the line.
func (l *line) receive() (m message, came bool, err error) {
	text, end := l.reader.ReadBytes('\n')
	if end != nil {
		return m, false, nil
	}
	d := json.NewDecoder(bytes.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(&m); err != nil || m.Type == "" {
		return m, true, fmt.Errorf("the game sent a message that this library does not know: %.200s", bytes.TrimSpace(text))
	}
	return m, true, nil
}

// wanted is an event that the program asked for. A limit is 1 or more, and 0 means that the event has none.
type wanted struct {
	event string
	limit int64
}

func (w wanted) String() string {
	if w.limit == 0 {
		return w.event
	}
	return fmt.Sprintf("%s with the limit %d", w.event, w.limit)
}

// program is the way to the game from the inside: the handlers, the line, what came over it and was
// not taken yet, and what the handler of this moment has read.
type program struct {
	address string
	errors  io.Writer        // where a failure is printed
	exit    func(status int) // ends the program

	asking sync.Mutex // one goroutine at a time asks the game
	asked  int64      // how often
	// A sender's id must be unique within one company in one city, also after a new start and among
	// the programs of the company. So the ids of every run begin with a random part.
	id string

	hello  sync.Once
	line   *line
	ending sync.Once

	// handling is the number of the goroutine that runs a handler now, or 0. What it reads is kept. Any
	// other goroutine reads the city as it is now: nothing would ever say that its data is old.
	handling atomic.Int64
	kept     kept   // only the goroutine with that number touches it, and run between two handlers
	event    *int64 // the number of its event, in the same way

	mu       sync.Mutex
	handlers map[wanted]func(json.RawMessage) error
	order    []wanted // as the program named them
	actions  map[string]action
	declared []string // the names of the actions, as the program declared them
	running  bool     // Run was called

	// What came and was not taken yet. The goroutine that hands out the events and one that asks may wait
	// at the same moment. One of them reads the line, for both.
	came    *sync.Cond // with mu
	reading bool
	over    bool // the game closed the line
	events  []message
	answers []message
}

func newProgram(address string) *program {
	random := make([]byte, 6)
	_, _ = rand.Read(random) // it never fails
	p := &program{address: address, errors: os.Stderr, exit: os.Exit, id: hex.EncodeToString(random), handlers: map[wanted]func(json.RawMessage) error{}}
	p.came = sync.NewCond(&p.mu)
	return p
}

// ---------------------------------------------------------------- the line

// connect opens the line at the first need, and waits for hello.
func (p *program) connect() {
	p.hello.Do(func() {
		learn(stack(1))
		if p.address == "" {
			p.stop("DELIVERY_SOCKET is not set: the code container or the runner sets it to the game's socket")
		}
		shown := p.address
		if where, isPort := strings.CutPrefix(shown, "tcp://"); isPort {
			where, _, _ = strings.Cut(where, "/") // the secret stays out of the log
			shown = "tcp://" + where
		}
		l, err := dial(p.address)
		if err != nil {
			var on *net.OpError
			if errors.As(err, &on) {
				err = on.Err // without the address, which may hold the secret
			}
			p.stop(fmt.Sprintf("no game answers at %s: %v", shown, err))
		}
		first, came, err := l.receive()
		switch {
		case err != nil:
			p.stop(err.Error())
		case !came:
			p.stop(fmt.Sprintf("no game answers at %s: it closed the socket", shown))
		case first.Type != "hello":
			p.stop(fmt.Sprintf("the game did not begin with hello, but with %q", first.Type))
		}
		p.line = l
	})
}

// stop ends a program that cannot take part in a game.
func (p *program) stop(why string) {
	_, _ = fmt.Fprintln(p.errors, why)
	p.exit(1)
}

// theReady is the id of the message ready. It is answered only when something is wrong with it.
const theReady = "ready"

// take waits for the next event or the next answer. A message of the other kind that comes meanwhile is
// kept for the one who wants it. Without a message the game is over.
func (p *program) take(from *[]message) (message, bool) {
	p.mu.Lock()
	for {
		if len(*from) > 0 {
			m := (*from)[0]
			*from = (*from)[1:]
			p.mu.Unlock()
			return m, true
		}
		if p.over {
			p.mu.Unlock()
			return message{}, false
		}
		if p.reading {
			p.came.Wait()
			continue
		}
		p.reading = true
		p.mu.Unlock()
		m, came, err := p.line.receive()
		if err != nil {
			p.stop(err.Error())
		}
		if m.Type == "answer" && text(m.ID) == theReady {
			why, ends := "the game does not start this program: "+text(m.Error), true
			p.line.send(deliveryapi.SocketMessage{Type: "error", Error: &why, Ends: &ends}) // so the player reads it, too
			p.stop(why)
		}
		p.mu.Lock()
		p.reading = false
		switch {
		case !came:
			p.over = true
		case m.Type == "event":
			p.events = append(p.events, m)
		case m.Type == "answer":
			p.answers = append(p.answers, m)
		}
		p.came.Broadcast()
	}
}

// longestEnd is how long a program may go on when its game is over, for example in what main does
// after Run. The server ends it after 10 seconds.
const longestEnd = 5 * time.Second

// gameOver ends the goroutine that asked a game that is over. It never returns. No recover holds this up,
// and what was deferred still runs.
func (p *program) gameOver() {
	p.end()
	if goroutine() == 1 {
		p.exit(0) // main cannot end in any other way
	}
	runtime.Goexit()
}

// end makes sure that the program ends, whatever its goroutines wait for.
func (p *program) end() {
	p.ending.Do(func() {
		p.mu.Lock()
		p.over = true
		p.came.Broadcast()
		p.mu.Unlock()
		_ = p.line.conn.Close()
		time.AfterFunc(longestEnd, func() { p.exit(0) })
	})
}

// ---------------------------------------------------------------- asking

// ask sends a message and waits for its answer. An event that comes meanwhile is handed out after the
// handler that waits: one handler at a time.
func (p *program) ask(m deliveryapi.SocketMessage) message {
	p.connect()
	p.asking.Lock()
	defer p.asking.Unlock()
	p.asked++
	id := p.id + "-" + strconv.FormatInt(p.asked, 10)
	m.ID = &id
	if !p.line.send(m) {
		p.gameOver()
	}
	for {
		got, came := p.take(&p.answers)
		if !came {
			p.gameOver()
		}
		// When the server cannot read a message far enough to know its id, its answer has none.
		if got.ID != nil && *got.ID != id || got.ID == nil && got.Error == nil {
			continue
		}
		if got.Error != nil {
			panic(&Error{Text: *got.Error, Code: text(got.Code)})
		}
		return got
	}
}

func text(t *string) string {
	if t == nil {
		return ""
	}
	return *t
}

func written(params map[string]any) json.RawMessage {
	t, err := json.Marshal(params)
	if err != nil {
		panic(&Error{Text: "this cannot be sent to the game: " + err.Error()})
	}
	return t
}

func (p *program) read(name string, into any) {
	mine := p.handling.Load() == goroutine()
	var value *keptValue
	if mine {
		value = p.kept[name]
	}
	if value == nil {
		value = &keptValue{text: p.ask(deliveryapi.SocketMessage{Type: "read", Name: &name}).Value}
		if mine {
			p.kept[name] = value
		}
	}
	if err := value.put(into); err != nil {
		panic(&Error{Text: fmt.Sprintf("%s cannot be read: %v", name, err)})
	}
}

func (p *program) operate(name string, params map[string]any, into any) {
	got := p.ask(deliveryapi.SocketMessage{Type: "operation", Name: &name, Params: written(params), Number: p.answering()})
	if into == nil {
		return
	}
	if err := json.Unmarshal(got.Value, into); err != nil {
		panic(&Error{Text: fmt.Sprintf("the answer to %s cannot be read: %v", name, err)})
	}
}

// answering is the number of the event whose handler asks now, for the history of decisions. Any other goroutine
// answers no event.
func (p *program) answering() *int64 {
	if p.handling.Load() != goroutine() {
		return nil
	}
	return p.event
}

func (p *program) command(name string, params map[string]any) Answer {
	m := deliveryapi.SocketMessage{Type: "command", Name: &name, Params: written(params), Number: p.answering()}
	if file, line := caller(); file != "" {
		m.File, m.Line = &file, &line
	}
	got := p.ask(m)
	return Answer{Accepted: got.Accepted != nil && *got.Accepted, Code: text(got.Code), CommandID: text(got.CommandID)}
}

// ---------------------------------------------------------------- the handlers

func (p *program) subscribe(event string, limit *int, handle func(json.RawMessage) error) {
	learn(stack(1))
	if handle == nil {
		panic(&Error{Text: fmt.Sprintf("a handler for the event %s has to be a function, and this one is nil", event)})
	}
	w := wanted{event: event}
	if limit != nil {
		if *limit < 1 {
			panic(&Error{Text: fmt.Sprintf("the limit of the event %s has to be 1 or more, because it comes when a car has less", event)})
		}
		w.limit = int64(*limit)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, there := p.handlers[w]
	switch {
	case there && !p.running:
		panic(&Error{Text: fmt.Sprintf("there are two handlers for the event %s. Only one function gets it, so let it do both", w)})
	case !there && p.running:
		panic(&Error{Text: fmt.Sprintf("a handler for the event %s has to be there before delivery.Run is called", w)})
	case !there:
		p.order = append(p.order, w)
	}
	p.handlers[w] = handle
}

func (p *program) run() {
	p.mu.Lock()
	again := p.running
	p.running = true
	var events []deliveryapi.Subscription
	for _, w := range p.order {
		s := deliveryapi.Subscription{Name: w.event}
		if w.limit != 0 {
			s.Limit = &w.limit
		}
		events = append(events, s)
	}
	p.mu.Unlock()
	if again {
		panic(&Error{Text: "delivery.Run was called a second time. It is the last line of main"})
	}
	p.connect()
	p.mu.Lock()
	var said []map[string]any
	for _, name := range p.declared {
		said = append(said, p.actions[name].said)
	}
	p.mu.Unlock()
	for _, one := range said {
		p.operate(deliveryapi.OperationDeclareAction, one, nil)
	}
	id := theReady
	if p.line.send(deliveryapi.SocketMessage{Type: "ready", ID: &id, Events: events}) {
		for {
			m, came := p.take(&p.events)
			if !came || !p.handle(m) {
				break
			}
		}
	}
	p.end()
}

// handle calls the handler of one event, and says whether the game goes on. A handler that fails does not
// stop the program. It runs in a goroutine of its own, so that nothing it does to its goroutine ends the
// program.
func (p *program) handle(m message) bool {
	var named struct {
		Name   string `json:"name"`
		Limit  int64  `json:"x"`
		Action string `json:"action"`
	}
	_ = json.Unmarshal(m.Event, &named) // without a name there is no handler
	p.mu.Lock()
	h, there := p.handlers[wanted{named.Name, named.Limit}]
	if a, declared := p.actions[named.Action]; declared && named.Name == deliveryapi.EventActionCalled {
		h, there = func(event json.RawMessage) error { p.call(a, named.Action, event); return nil }, true
	}
	p.mu.Unlock()
	if there {
		p.kept, p.event = kept{}, m.Number
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer p.handling.Store(0)
			defer func() {
				if why := recover(); why != nil {
					p.failed(told(why), m.Number)
				}
			}()
			p.handling.Store(goroutine())
			if err := h(m.Event); err != nil {
				panic(&Error{Text: fmt.Sprintf("the event %s cannot be read: %v", named.Name, err)})
			}
		}()
		<-done
	}
	return p.line.send(deliveryapi.SocketMessage{Type: "done", Number: m.Number})
}

// failed tells the game about a failure in a handler, and prints it.
func (p *program) failed(f failure, event *int64) {
	m := deliveryapi.SocketMessage{Type: "error", Error: &f.text, Number: event}
	if f.file != "" {
		m.File, m.Line = &f.file, &f.line
	}
	p.line.send(m)
	_, _ = fmt.Fprintln(p.errors, f.text)
}

// goroutine is the number of the goroutine that calls it. Go shows it only in the text of a stack. The
// goroutine of main has the number 1.
func goroutine() int64 {
	var b [64]byte
	fields := bytes.Fields(b[:runtime.Stack(b[:], false)]) // goroutine 7 [running]:
	if len(fields) < 2 {
		return -1
	}
	n, err := strconv.ParseInt(string(fields[1]), 10, 64)
	if err != nil {
		return -1
	}
	return n
}
