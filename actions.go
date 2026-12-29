package delivery

import (
	"encoding/json"
	"fmt"

	"github.com/oduvan/simgit-delivery-go/internal/deliveryapi"
)

// Parameter is one value that a caller of an action gives. Make it with Number, Text, Switch or Choice.
type Parameter struct{ said deliveryapi.ActionParameter }

// Number is a parameter that is a whole number.
func Number(name string) Parameter {
	return Parameter{deliveryapi.ActionParameter{Name: name, Type: "number"}}
}

// Text is a parameter that is a text.
func Text(name string) Parameter {
	return Parameter{deliveryapi.ActionParameter{Name: name, Type: "text"}}
}

// Switch is a parameter that is yes or no.
func Switch(name string) Parameter {
	return Parameter{deliveryapi.ActionParameter{Name: name, Type: "switch"}}
}

// Choice is a parameter that is one of the given texts.
func Choice(name string, choices ...string) Parameter {
	return Parameter{deliveryapi.ActionParameter{Name: name, Type: "choice", Choices: choices}}
}

// Lowest sets the lowest value of a number.
func (p Parameter) Lowest(n int) Parameter {
	v := int64(n)
	p.said.Lowest = &v
	return p
}

// Highest sets the highest value of a number.
func (p Parameter) Highest(n int) Parameter {
	v := int64(n)
	p.said.Highest = &v
	return p
}

// Given are the values that the caller of an action gave. The game has checked them against the parameters.
type Given struct {
	action string
	values map[string]json.RawMessage
}

// Number is the value of a parameter made with Number.
func (g Given) Number(name string) (n int) { g.read(name, &n); return n }

// Text is the value of a parameter made with Text or Choice.
func (g Given) Text(name string) (s string) { g.read(name, &s); return s }

// Switch is the value of a parameter made with Switch.
func (g Given) Switch(name string) (b bool) { g.read(name, &b); return b }

func (g Given) read(name string, into any) {
	raw, there := g.values[name]
	if !there {
		panic(&Error{Text: fmt.Sprintf("the action %s has no parameter %s", g.action, name)})
	}
	if err := json.Unmarshal(raw, into); err != nil {
		panic(&Error{Text: fmt.Sprintf("the parameter %s of the action %s is another kind of value: %v", name, g.action, err)})
	}
}

// Action makes a function an action, which you, the CLI and an AI assistant can call while the program runs:
//
//	delivery.Action("set_highest_bid", "The most this company bids for a car", func(given delivery.Given) any {
//		delivery.Memory.Set("highest_bid", given.Number("amount"))
//		return "done"
//	}, delivery.Number("amount").Lowest(0).Highest(20000))
//
// What the function returns is the answer that the caller sees, written as fmt.Print would write it. With nil
// there is no answer. Declare the actions before delivery.Run.
func Action(name, text string, do func(Given) any, parameters ...Parameter) {
	inside.declare(name, text, do, parameters)
}

// Publish shows a value next to the actions, such as Publish("delivered today", 12).
func Publish(name string, value any) {
	inside.operate(deliveryapi.OperationPublish, map[string]any{"name": name, "value": fmt.Sprint(value)}, nil)
}

type action struct {
	said map[string]any
	do   func(Given) any
}

// declare keeps an action, and tells the game about it, at once when the program runs already.
func (p *program) declare(name, text string, do func(Given) any, parameters []Parameter) {
	learn(stack(1))
	if do == nil {
		panic(&Error{Text: fmt.Sprintf("the action %s needs a function, and this one is nil", name)})
	}
	all := []deliveryapi.ActionParameter{}
	for _, one := range parameters {
		all = append(all, one.said)
	}
	said := map[string]any{"name": name, "parameters": all}
	if text != "" {
		said["text"] = text
	}
	p.mu.Lock()
	_, there := p.actions[name]
	running := p.running
	if there && !running {
		p.mu.Unlock()
		panic(&Error{Text: fmt.Sprintf("there are two actions with the name %s", name)})
	}
	if !there {
		p.declared = append(p.declared, name)
	}
	if p.actions == nil {
		p.actions = map[string]action{}
	}
	p.actions[name] = action{said, do}
	p.mu.Unlock()
	if running {
		p.operate(deliveryapi.OperationDeclareAction, said, nil)
	}
}

// call does a called action, and answers with what its function returns.
func (p *program) call(a action, name string, event json.RawMessage) {
	var called struct {
		Call   int64                      `json:"call"`
		Values map[string]json.RawMessage `json:"values"`
	}
	if err := json.Unmarshal(event, &called); err != nil {
		panic(&Error{Text: fmt.Sprintf("the call of the action %s cannot be read: %v", name, err)})
	}
	if result := a.do(Given{name, called.Values}); result != nil {
		p.operate(deliveryapi.OperationAnswer, map[string]any{"call": called.Call, "value": fmt.Sprint(result)}, nil)
	}
}
