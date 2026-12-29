package delivery

import (
	"fmt"
	"io"
	"time"

	"github.com/oduvan/simgit-delivery-go/internal/deliveryapi"
)

// Inside is a program of its own for a test, with what a player uses.
type Inside struct {
	Me     MyCompany
	City   TheCity
	On     Handlers
	Memory CompanyMemory
	p      *program
}

func NewInside(address string, errors io.Writer, exit func(status int)) *Inside {
	p := newProgram(address)
	p.errors, p.exit = errors, exit
	return &Inside{Me: MyCompany{p}, City: TheCity{p}, On: Handlers{p}, Memory: CompanyMemory{p}, p: p}
}

func (i *Inside) Run() { i.p.run() }
func (i *Inside) Publish(name string, value any) {
	i.p.operate(deliveryapi.OperationPublish, map[string]any{"name": name, "value": fmt.Sprint(value)}, nil)
}
func (i *Inside) Action(name, text string, do func(Given) any, parameters ...Parameter) {
	i.p.declare(name, text, do, parameters)
}
func (i *Inside) Log(values ...any)          { logTo(i.p, values) }
func (i *Inside) Cities() []CityEntry        { return citiesOf(i.p) }
func (i *Inside) Read(name string, into any) { i.p.read(name, into) }

// OutsideQuick is Outside, with pauses that a test can wait for.
func OutsideQuick(city string, again time.Duration) (*OutsideCity, error) {
	return outsideWith(city, patience{timeout: 10 * time.Second, again: again, pause: time.Millisecond, longest: 20 * time.Millisecond})
}
