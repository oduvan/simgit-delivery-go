package delivery_test

import (
	"slices"
	"testing"

	delivery "github.com/oduvan/simgit-delivery-go"
)

// A car at place 5 that has taken order 12 and has a part of it on board, and next to it a car on a road.
var working = object{"value": object{"cars": []object{
	{"id": "1", "place": "5", "orders": []string{"12", "9", "10"}, "cargo": []object{{"order": "12", "item": "1", "weight": 30}, {"order": "12", "item": "2", "weight": 5}, {"order": "9", "item": "2", "weight": 80}}},
	{"id": "2", "road": "3", "route": []string{"7", "8"}, "orders": []string{}, "cargo": []object{}},
}}}

func someOrders(more ...object) object {
	return object{"value": append([]object{
		{"id": "10", "shop": object{"id": "4", "place": "44"}, "items": []object{{"item": "1", "weight": 10}}, "weight": 10, "fee": 70, "taken_by": "1"},
		{"id": "11", "shop": object{"id": "4", "place": "44"}, "items": []object{{"item": "2", "weight": 10}}, "weight": 10, "fee": 90, "can_be_taken": true},
		{"id": "12", "shop": object{"id": "3", "place": "33"}, "items": []object{{"item": "1", "weight": 30}, {"item": "2", "weight": 20}, {"item": "3", "weight": 40}}, "weight": 90, "fee": 240, "taken_by": "1"},
	}, more...)}
}

func TestOrdersAndTheirHelpers(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		w.On.Idle(func(delivery.IdleEvent) {
			car, _ := w.Me.Car("1")
			mine := car.Orders()
			// They are in the order in which the car took them. Order 9 ran out of time since the car was read.
			if len(mine) != 2 || mine[1].ID != "10" || mine[0].ID != "12" || mine[0].Shop.Place != "33" || mine[0].Fee != 240 {
				t.Errorf("the orders of the car are %+v", mine)
				return
			}
			if car.HasAll(mine[0]) {
				t.Error("the car has all, and two items are missing")
			}
			if storage, there := mine[0].NextStorage(car); !there || storage.Place != "21" || storage.Name != "Storage North" {
				t.Errorf("the next storage is %+v, %v", storage, there)
			}
			other, there := w.City.Order("11")
			if !there || !other.CanBeTaken || other.Weight != 10 {
				t.Errorf("order 11 is %+v, %v", other, there)
			}
			second, _ := w.Me.Car("2")
			if len(second.Orders()) != 0 {
				t.Errorf("car 2 has the orders %v", second.Orders())
			}
			if storage, _ := other.NextStorage(second); storage.Place != "22" {
				t.Errorf("for a car on a road the next storage is %+v", storage)
			}
			gone, there := w.City.Order("99")
			if there || car.HasAll(gone) || gone.ID != "99" {
				t.Errorf("order 99 is %+v, %v", gone, there)
			}
			if _, there := gone.NextStorage(car); there {
				t.Error("there is a storage for an order that is not there")
			}
		})
		w.start()
		w.event(1, "idle", object{"car": "1"})
		w.answer(w.gets(object{"type": "read", "name": "me"}), working)
		w.answer(w.gets(object{"type": "read", "name": "orders"}), someOrders())
		w.answer(w.gets(object{"type": "operation", "name": "city.nearest", "params": object{"place": "5", "kind": "storage", "items": []string{"2", "3"}}}),
			object{"value": object{"id": "6", "kind": "storage", "name": "Storage North", "place": "21"}})
		w.answer(w.gets(object{"type": "operation", "name": "city.nearest", "params": object{"place": "7", "kind": "storage", "items": []string{"2"}}}),
			object{"value": object{"id": "7", "kind": "storage", "place": "22"}})
		w.gets(object{"type": "done"})
		w.ends()
	})
}

func TestACarThatHasAll(t *testing.T) {
	w := newWorld(t, "unix")
	w.On.OrdersChanged(func(e delivery.OrdersChangedEvent) {
		if !slices.Equal(e.Added, []string{"13"}) || len(e.Gone) != 0 {
			t.Errorf("the event is %+v", e)
		}
		car, _ := w.Me.Car("1")
		small, _ := w.City.Order("13")
		if !car.HasAll(small) {
			t.Error("the car has not all of order 13")
		}
		if storage, there := small.NextStorage(car); there {
			t.Errorf("nothing is missing, and the next storage is %+v", storage)
		}
		if car.Load(small.ID).Code != delivery.CodeNotInStock {
			t.Error("the code of the answer is lost")
		}
		car.Deliver(small.ID, delivery.Reason("all on board"))
	})
	w.start(object{"name": "orders_changed"})
	w.event(1, "orders_changed", object{"added": []string{"13"}, "taken": []string{}, "gone": []string{}})
	w.answer(w.receive(), object{"value": object{"cars": []object{{"id": "1", "place": "5", "orders": []string{"13"}, "cargo": []object{{"order": "13", "item": "2", "weight": 10}}}}}})
	w.answer(w.receive(), someOrders(object{"id": "13", "items": []object{{"item": "2", "weight": 10}}}))
	w.answer(w.gets(object{"type": "command", "name": "car.load", "params": object{"car": "1", "order": "13"}}), object{"accepted": false, "code": "not_in_stock"})
	w.answer(w.gets(object{"type": "command", "name": "car.deliver", "params": object{"car": "1", "order": "13", "reason": "all on board"}}), object{"accepted": true, "command_id": "4"})
	w.gets(object{"type": "done"})
	w.ends()
}
