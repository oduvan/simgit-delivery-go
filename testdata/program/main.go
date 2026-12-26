// A program for the tests: the reason of the event idle says what it does.
package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"

	"example.com/ana.k/cars/lib/plan.v2"
	delivery "github.com/oduvan/simgit-delivery-go"
)

type odd struct{ Car int }

type broken struct{}

func (broken) Error() string { panic("no text") }

func main() {
	defer fmt.Println("main ends in order")
	delivery.On.Idle(func(event delivery.IdleEvent) {
		car := delivery.Car{MyCar: delivery.MyCar{ID: event.Car}}
		if c, there := delivery.Me.Car(event.Car); there {
			car = c
		}
		handle(event.Why, car)
	})
	switch os.Getenv("DELIVERY_TEST_START") {
	case "reads":
		fmt.Println("the tick is", delivery.City.Tick())
	case "elsewhere":
		go delivery.Run()
		select {}
	}
	delivery.Run()
}

func handle(why string, car delivery.Car) {
	var none []int
	switch why {
	case "drive":
		plan.Drive(car)
	case "index":
		fmt.Println(none[len(why)]) // line 46
	case "nil":
		var c *delivery.Car
		fmt.Println(c.ID)
	case "library":
		_ = strings.Repeat("x", -len(why))
	case "below":
		plan.Fail(errors.New("the plan has a hole"))
	case "refused":
		delivery.Memory.Set("plan", "north")
	case "try":
		_ = delivery.Try(func() {
			fmt.Println(none[1])
		})
	case "deferred":
		defer func() {
			_ = recover()
			panic("while it tidies up")
		}()
		panic("the first one")
	case "odd":
		panic(odd{3})
	case "broken":
		panic(broken{})
	case "long":
		panic(strings.Repeat("é", 20_000))
	case "goexit":
		runtime.Goexit()
	case "goroutine":
		go plan.Fail(errors.New("nobody catches it"))
		select {}
	case "deep":
		fmt.Println(deep(0))
	}
}

func deep(n int) int { return deep(n+1) + 1 }
