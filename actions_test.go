package delivery_test

import (
	"testing"

	delivery "github.com/oduvan/simgit-delivery-go"
)

func TestActionsAreDeclaredCalledAndAnswered(t *testing.T) {
	both(t, func(t *testing.T, w *world) {
		w.Action("bid", "The most for a car", func(given delivery.Given) any {
			w.Publish("most", given.Number("most"))
			return given.Text("how")
		}, delivery.Number("most").Lowest(0).Highest(500), delivery.Choice("how", "now", "later"))
		w.Action("stop", "", func(delivery.Given) any { return nil })
		go func() {
			defer close(w.done)
			w.Run()
		}()
		w.accept()
		first := w.gets(object{"type": "operation", "name": "declare_action", "params": object{"name": "bid", "text": "The most for a car", "parameters": []object{
			{"name": "most", "type": "number", "lowest": 0, "highest": 500},
			{"name": "how", "type": "choice", "choices": []string{"now", "later"}}}}})
		w.answer(first, object{"value": object{}})
		second := w.gets(object{"name": "declare_action", "params": object{"name": "stop", "parameters": []object{}}})
		w.answer(second, object{"value": object{}})
		w.gets(object{"type": "ready"})

		w.event(1, "action_called", object{"call": 7, "action": "bid", "caller": "cli", "values": object{"most": 3, "how": "now"}})
		published := w.gets(object{"name": "publish", "params": object{"name": "most", "value": "3"}})
		w.answer(published, object{"value": object{}})
		answered := w.gets(object{"name": "answer", "params": object{"call": 7, "value": "now"}, "number": 1})
		w.answer(answered, object{"value": object{}})
		w.gets(object{"type": "done", "number": 1})

		w.event(2, "action_called", object{"call": 8, "action": "stop", "caller": "ui", "values": object{}})
		w.gets(object{"type": "done", "number": 2})
		w.ends()
	})
}
