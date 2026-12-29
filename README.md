# delivery: the Go client library of Delivery

Delivery is a programming game: you run a delivery company in a city, by code. This is the
library your Go program imports to take part in the game.

```go
package main

import delivery "github.com/oduvan/simgit-delivery-go"

func main() {
	delivery.On.Idle(func(event delivery.IdleEvent) {
		car, _ := delivery.Me.Car(event.Car)
		for _, order := range delivery.City.Orders() {
			if order.CanBeTaken && order.Weight <= car.FreeCapacity {
				storage, _ := order.NextStorage(car)
				car.GoTo(storage.Place, delivery.Reason("order "+order.ID))
				return
			}
		}
	})
	delivery.Run()
}
```

Register your handlers in `main`, and call `delivery.Run()` as its last line. It hands the events to your handlers,
one at a time, until the game ends the program. Your program gets only the events it has a handler for. Each event
carries only its own data; read the rest when you need it, with `Me`, `City`, `City.Orders()`, `City.Businesses()`,
`Markets.Cars()`, `City.Map()`, `Memory` and `Read(name, &value)`. A field that the game left out, such as the place
of a car that is on a road, has the empty value of its type. A car's commands are its methods, such as
`car.GoTo(place)` and `car.Halt()`, those of a driver are its own too: `driver.Assign(car.ID)`, and those of the
company are methods of `Me`, such as `Me.Bid(offer, amount)`. Every command can take a `delivery.Reason("...")`, which
the game shows in your history of decisions. `car.CanGoTo(place)` asks what a command would do, without sending it.

`Me.Car(id)`, `Me.Driver(id)`, `City.Order(id)` and `City.Business(id)` find one thing by its id, and say whether it
is there. Three helpers put together what you would read anyway: `car.Orders()` are the orders the car has taken,
`car.HasAll(order)` says whether all their goods are on board, and `order.NextStorage(car)` is the nearest storage
with something that is still missing.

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
itself. You add it to your `go.mod` so that your editor knows the names, and for a program that runs outside of
the game.

## Installing and updating

In your repository, next to `go.mod`:

```sh
go get github.com/oduvan/simgit-delivery-go@latest
```

**The same line brings an old library up to date.** The tag of a release, such as `v0.3.0`, begins with the version of
the player API that it was made for. When your library has become too old for the game, the game says so by
itself: a call of a program outside gets a `*delivery.Error` with the code `tool_too_old`. That request did nothing. When
the answer to an earlier try of the same command got lost, the error says that nobody knows whether the game did it.

## A program outside of the game

You do not have to upload your program. It can run on your own machine and control your company in a
live city from there, with the access key that `delivery login` stored, or the one in `DELIVERY_KEY`.
It can do the same, with one difference: no event is sent to it. It asks what changed.

```go
city, err := delivery.Outside("riverton")
if err != nil {
	log.Fatal(err)
}
for tick := city.Tick(); ; {
	changed := city.Changes(tick) // waits a moment when nothing changed
	for _, event := range changed.Events {
		if event.Name == "idle" {
			car, _ := city.Me.Car(event.Car)
			car.GoTo("12", delivery.Reason("the nearest storage"))
		}
	}
	tick = changed.Tick
}
```

With `city.OwnChanges(tick)` it gets only the events that your company alone is told of, and waits for the next of them. A program that
has no interest in the orders of others reads much less this way.

`city.Me`, `city.Orders()`, `city.Markets`, `city.Map()`, `city.Memory` and a car's commands have the names they have inside. Nothing
that is read is kept: every read asks the game. When the server is away for a moment, the library asks
again for a minute, and a command is never done twice.

The game changes, and a library that was installed long ago may no longer fit. The game says so by itself:
your program gets a `*delivery.Error` with the code `delivery.CodeToolTooOld`, whose sentence says how to
update. `delivery.CodeToolTooNew` means the opposite: the library is newer than the game. Inside the game
neither can happen, because there the game supplies the library.

## How it is made

- `api.go` and `internal/deliveryapi/api.go` hold every name and shape of the player API. They are
  **generated** from the game's API description and written here by the game's release step. Never
  edit them by hand.
- The rest is the core, written by hand: `delivery.go` is what a program uses, `socket.go` the
  connection to the game and the handing out of events, `failure.go` what is said about an error,
  `outside.go` the way to the game over HTTPS, `orders.go` the helpers. It
  holds no name of an event or a command, so a new command in the game needs no change here.

It needs Go 1.24 or newer, and nothing but Go's standard library.

## Tests

```sh
go test -race ./...
```

## Actions

A function can be an **action**. You, the CLI and an AI assistant can call it while the program
runs. What it returns is the answer. Declare the actions before `delivery.Run`.

```go
delivery.Action("set_highest_bid", "The most this company bids for a car", func(given delivery.Given) any {
	amount := given.Number("amount")
	delivery.Memory.Set("highest_bid", amount)
	delivery.Publish("highest bid", amount)
	return fmt.Sprint("highest bid is now ", amount)
}, delivery.Number("amount").Lowest(0).Highest(20000))
```

A parameter is a `Number`, a `Text`, a `Switch` or a `Choice`. `Publish` shows a value next to the
actions.
