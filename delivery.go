// Package delivery is the client library of Delivery, a programming game: you run a delivery
// company in a city, by code. A program registers its handlers in main, and then calls Run:
//
//	func main() {
//		delivery.On.Idle(func(event delivery.IdleEvent) {
//			car, _ := delivery.Me.Car(event.Car)
//			car.GoTo("12", delivery.Reason("the nearest storage"))
//		})
//		delivery.Run()
//	}
//
// The program gets only the events that it has a handler for, one at a time. An event carries only its
// own data. The rest is read when it is needed, with Me, City, Markets, Memory and Read. What a handler reads
// stays the same until the handler ends, also after its own commands: the game applies commands at the
// next tick.
//
// A refused command is an answer. When the game cannot do at all what it is asked, the call panics with an
// *Error. In a handler nobody has to catch it: the library tells the game about it, with the file and the
// line, and the next event is handled as usual. Try gives it back as an ordinary error.
//
// A program may start goroutines of its own. They may read and send at any moment, and they always read the
// city as it is now. An error in one of them ends the whole program, as always in Go.
package delivery

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"runtime/debug"
	"strings"

	"github.com/oduvan/simgit-delivery-go/internal/deliveryapi"
)

// What a program inside of the game uses: uploaded code, and the same code in a local run.
var (
	// Me is the company of this program: its cash, its cars, and what they can do.
	Me = MyCompany{inside}
	// City is the city that the company is in.
	City = TheCity{inside}
	// Markets are the markets of the city: what is on offer on each of them.
	Markets = TheMarkets{inside}
	// On takes the handlers: On.Idle(func(event delivery.IdleEvent) { ... }).
	On = Handlers{inside}
	// Memory is the memory of the company. It lasts when the program starts again.
	Memory = CompanyMemory{inside}
)

var inside = newProgram(os.Getenv("DELIVERY_SOCKET"))

// deepest is how many bytes the calls of one goroutine may use.
const deepest = 32 << 20

// A function that calls itself without an end would take all the memory that a program may have. Then the system
// ends the program, and nobody knows where it went wrong. With a limit Go ends it, and prints the line.
func init() {
	if inside.address != "" {
		debug.SetMaxStack(deepest)
	}
}

// Run hands the events to the handlers until the game ends the program. It is the last line of main.
func Run() { inside.run() }

// Log writes a line into the log of the company. Several values are written with a space between them.
func Log(values ...any) { logTo(inside, values) }

// Cities are the cities of the player, and the shared cities that are listed.
func Cities() []CityEntry { return citiesOf(inside) }

// Read reads any readable data by its name: var m delivery.Map; delivery.Read("city.map", &m).
func Read(name string, into any) { inside.read(name, into) }

// Error is what the game says when it cannot do at all what it was asked. A refused command is none: see
// Answer.
type Error struct {
	// A sentence that says why.
	Text string
	// One of the refusal codes, when one fits, such as CodeUnknown.
	Code string
}

func (e *Error) Error() string { return e.Text }

// Try calls do, and gives back the *Error that stopped it, or nil. Any other panic goes on.
func Try(do func()) (err error) {
	defer func() {
		switch why := recover().(type) {
		case nil:
		case *Error:
			err = why
		default:
			panic(why)
		}
	}()
	do()
	return nil
}

// CompanyMemory is the memory of a company: values with a name, which all its programs share.
type CompanyMemory struct{ game game }

// Get reads one value, and says whether it is there.
func (m CompanyMemory) Get(name string) (value string, there bool) {
	var found deliveryapi.MemoryValue
	err := Try(func() {
		m.game.operate(deliveryapi.OperationMemoryRead, map[string]any{"name": name}, &found)
	})
	if err != nil {
		if err.(*Error).Code == CodeUnknown {
			return "", false
		}
		panic(err) // the game could not look, which does not mean that nothing is there
	}
	return found.Value, true
}

// Set writes one value. A value is text, and anything else is written as fmt.Print would print it.
func (m CompanyMemory) Set(name string, value any) {
	m.game.operate(deliveryapi.OperationMemoryWrite, map[string]any{"name": name, "value": fmt.Sprint(value)}, nil)
}

// Remove removes one value. When it is not there, nothing happens.
func (m CompanyMemory) Remove(name string) {
	m.game.operate(deliveryapi.OperationMemoryRemove, map[string]any{"name": name}, nil)
}

func logTo(g game, values []any) {
	text := strings.TrimSuffix(fmt.Sprintln(values...), "\n")
	g.operate(deliveryapi.OperationLog, map[string]any{"text": text}, nil)
}

func citiesOf(g game) []CityEntry {
	var all []CityEntry
	g.operate(deliveryapi.OperationCities, map[string]any{}, &all)
	return all
}

// kept is what one handler read. When it reads the same again, it gets the same.
type kept map[string]*keptValue

type keptValue struct {
	text json.RawMessage
	made map[reflect.Type]reflect.Value // of the text, for each type that was asked for
}

// put writes the value into what a pointer points to.
func (k *keptValue) put(into any) error {
	to := reflect.ValueOf(into)
	if to.Kind() != reflect.Pointer || to.IsNil() {
		return fmt.Errorf("a pointer is needed to read into, and not %T", into)
	}
	of := to.Type().Elem()
	made, there := k.made[of]
	if !there {
		made = reflect.New(of)
		if err := json.Unmarshal(k.text, made.Interface()); err != nil {
			return err
		}
		if k.made == nil {
			k.made = map[reflect.Type]reflect.Value{}
		}
		k.made[of] = made
	}
	to.Elem().Set(made.Elem())
	return nil
}
