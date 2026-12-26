# delivery: the Go client library of Delivery

Delivery is a programming game: you run a delivery company in a city, by code. This is the
library your Go program imports to take part in the game.

```go
package main

import delivery "github.com/oduvan/simgit-delivery-go"

func main() {
	delivery.On.Idle(func(event delivery.IdleEvent) {
		car, _ := delivery.Me.Car(event.Car)
		car.GoTo("12", delivery.Reason("the nearest storage"))
	})
	delivery.Run()
}
```

Register your handlers in `main`, and call `delivery.Run()` as its last line. It hands the events to
your handlers, one at a time, until the game ends the program. Your program gets only the events it
has a handler for. Each event carries only its own data; read the rest when you need it, with `Me`,
`City`, `City.Map()`, `Memory` and `Read(name, &value)`. A field that the game left out, such as the
place of a car that is on a road, has the empty value of its type. A car's commands are its methods,
such as `car.GoTo(place)` and `car.Halt()`, and every command can take a `delivery.Reason("...")`,
which the game shows in your history of decisions. `car.CanGoTo(place)` asks what a command would do,
without sending it.

What you read stays the same while one handler runs, also after your own commands: the game applies
commands at the next tick.

**When something goes wrong.** A refused command is an answer: look at `answer.Refused()` and
`answer.Code`. When the game cannot do at all what you asked, the call panics with a
`*delivery.Error`. You do not have to catch it. The library tells the game about it, with the file and
the line, and the next event is handled as usual. `delivery.Try(func() { ... })` gives it back as an
ordinary error.

**Goroutines.** Your program may start its own. A goroutine may read and send at any moment, and it
always reads the city as it is now. One goroutine at a time asks the game: a second call waits until
the first one has its answer. A panic in a goroutine of your own ends the whole program, as always in
Go. The game starts it again.

On the game's server your program runs in a code container, and the game supplies this library
itself. You add it to your `go.mod` so that your editor knows the names.

## How it is made

- `api.go` and `internal/deliveryapi/api.go` hold every name and shape of the player API. They are
  **generated** from the game's API description and written here by the game's release step. Never
  edit them by hand.
- The rest is the core, written by hand: `delivery.go` is what a program uses, `socket.go` the
  connection to the game and the handing out of events, `failure.go` what is said about an error. It
  holds no name of an event or a command, so a new command in the game needs no change here.

It needs Go 1.24 or newer, and nothing but Go's standard library.

## Tests

```sh
go test -race ./...
```
