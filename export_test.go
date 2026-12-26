package delivery

import "io"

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

func (i *Inside) Run()                       { i.p.run() }
func (i *Inside) Log(values ...any)          { logTo(i.p, values) }
func (i *Inside) Cities() []CityEntry        { return citiesOf(i.p) }
func (i *Inside) Read(name string, into any) { i.p.read(name, into) }
