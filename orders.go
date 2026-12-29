package delivery

// The helpers. They only combine what a program can read, and ask the game whenever a rule of the game is
// needed. api.go names them all, and a test looks for each of them here.

// Orders are the orders that the car has taken, in the order it took them.
func (c Car) Orders() []Order {
	if len(c.MyCar.Orders) == 0 {
		return nil
	}
	city, all := TheCity{c.game}, []Order{}
	for _, id := range c.MyCar.Orders {
		if order, there := city.Order(id); there { // it may have run out of time since the car was read
			all = append(all, order)
		}
	}
	return all
}

// HasAll says whether the car carries every item of the order.
func (c Car) HasAll(order Order) bool {
	return len(order.Items) > 0 && len(c.missing(order)) == 0
}

// missing are the items of an order that the car still has to load.
func (c Car) missing(order Order) (items []string) {
	for _, wanted := range order.Items {
		left := wanted.Weight
		for _, loaded := range c.Cargo {
			if loaded.Order == order.ID && loaded.Item == wanted.Item {
				left -= loaded.Weight
			}
		}
		if left > 0 {
			items = append(items, wanted.Item)
		}
	}
	return items
}

// NextStorage is the nearest storage, by route, that has an item the car still needs for this order. It asks
// City.Nearest. It says false when the car needs no more.
func (o Order) NextStorage(car Car) (Business, bool) {
	items := car.missing(o)
	if len(items) == 0 {
		return Business{}, false
	}
	from := car.Place
	if from == "" && len(car.Route) > 0 {
		from = car.Route[0] // it is on a road, and this is where it can turn off
	}
	return Business{TheCity{o.game}.Nearest(from, "storage", Items(items)), o.game}, true
}
