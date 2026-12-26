// Package plan is a package of the player's own, in a folder below another one.
package plan

import delivery "github.com/oduvan/simgit-delivery-go"

func Drive(car delivery.Car) {
	car.GoTo("12") // line 7
}

func Fail(err error) {
	panic(err) // line 11
}
