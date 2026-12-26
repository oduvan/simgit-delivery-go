package delivery_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	delivery "github.com/oduvan/simgit-delivery-go"
)

// build builds the program in testdata.
func build(t *testing.T, flags ...string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "program.exe")
	c := exec.Command("go", append(append([]string{"build"}, flags...), "-o", out, ".")...)
	c.Dir = filepath.Join("testdata", "program")
	c.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off")
	if text, err := c.CombinedOutput(); err != nil {
		t.Fatalf("the program does not build: %v\n%s", err, text)
	}
	return out
}

// running is a real program, and its game.
type running struct {
	*server
	out, err buffer
	ended    chan error
}

func begin(t *testing.T, program, start string) *running {
	t.Helper()
	network := "unix"
	if runtime.GOOS == "windows" {
		network = "tcp"
	}
	r := &running{server: listen(t, network), ended: make(chan error, 1)}
	ctx, stop := context.WithCancel(t.Context())
	c := exec.CommandContext(ctx, program)
	c.Env = append(os.Environ(), "DELIVERY_SOCKET="+r.address, "DELIVERY_TEST_START="+start)
	c.Stdout, c.Stderr = &r.out, &r.err
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { r.ended <- c.Wait() }()
	t.Cleanup(stop)
	r.accept()
	return r
}

// TestWhereAProgramFails runs a program as players write them, built in the two ways that the game builds it.
func TestWhereAProgramFails(t *testing.T) {
	for what, flags := range map[string][]string{"as on the server": {"-trimpath", "-ldflags=-s -w"}, "as in a local run": nil} {
		t.Run(what, func(t *testing.T) {
			r := begin(t, build(t, flags...), "")
			r.gets(object{"type": "ready", "events": []object{{"name": "idle"}}})
			number := 0
			idle := func(why string) {
				number++
				r.event(number, "idle", object{"car": "1", "why": why})
				r.answer(r.gets(object{"type": "read"}), twoCars)
			}
			idle("drive")
			r.answer(r.gets(object{"type": "command", "file": "lib/plan.v2/plan.go", "line": 7}), object{"accepted": true})
			r.gets(object{"type": "done", "number": number})

			for _, c := range []struct {
				why, file string
				line      int
				begins    string
				has       string
				not       string
			}{
				{"index", "main.go", 46, "panic: runtime error: index out of range [5] with length 0\n\ngoroutine ", " [running]:\nmain.handle(...)\n\tmain.go:46\nmain.main.func1(...)\n\tmain.go:", "simgit-delivery-go"},
				{"nil", "main.go", 49, "panic: runtime error: invalid memory address or nil pointer dereference\n", "\nmain.handle(...)\n\tmain.go:49\n", "runtime."},
				{"library", "main.go", 51, "panic: strings: negative Repeat count\n", "running]:\nstrings.Repeat(...)\n", "simgit-delivery-go"},
				{"below", "lib/plan.v2/plan.go", 11, "panic: the plan has a hole\n", "/plan%2ev2.Fail(...)\n\tlib/plan.v2/plan.go:11\nmain.handle(...)\n\tmain.go:53\n", "simgit-delivery-go"},
				{"refused", "main.go", 55, "panic: the database is away\n", "running]:\nmain.handle(...)\n\tmain.go:55\n", "simgit-delivery-go"},
				{"try", "main.go", 58, "panic: runtime error: index out of range [1] with length 0\n", "\n\tmain.go:58\nmain.handle(...)\n\tmain.go:57\n", "simgit-delivery-go"},
				{"deferred", "main.go", 63, "panic: while it tidies up\n", "running]:\nmain.handle.func", "the first one"},
				{"odd", "main.go", 67, "panic: main.odd({Car:3})\n", "", ""},
				{"broken", "main.go", 69, "panic: a main.broken, and it cannot be printed\n", "", "no text"},
			} {
				idle(c.why)
				if c.why == "refused" {
					r.answer(r.gets(object{"name": "memory_write"}), object{"error": "the database is away"})
				}
				m := r.gets(object{"type": "error", "file": c.file, "line": c.line, "number": number, "ends": nil})
				text, _ := m["error"].(string)
				if !strings.HasPrefix(text, c.begins) || !strings.Contains(text, c.has) || c.not != "" && strings.Contains(text, c.not) {
					t.Errorf("%s: it says %s", c.why, text)
				}
				r.gets(object{"type": "done", "number": number})
				for end := time.Now().Add(5 * time.Second); !strings.HasSuffix(r.err.String(), text+"\n"); time.Sleep(time.Millisecond) {
					if time.Now().After(end) {
						t.Fatalf("%s: it does not print what it says", c.why)
					}
				}
			}
			idle("long")
			if text := r.gets(object{"type": "error", "file": "main.go"})["error"].(string); len(text) > 10_100 || !utf8.ValidString(text) || !strings.Contains(text, " bytes are left out here ...\n") || !strings.HasSuffix(text, ")\n\tmain.go:28") {
				t.Errorf("a long one has %d bytes and ends with %q", len(text), text[len(text)-60:])
			}
			r.gets(object{"type": "done"})
			idle("goexit") // ends the handler, and not the program
			r.gets(object{"type": "done", "number": number})

			idle("goroutine")
			if err := soon(t, r.ended, "the program goes on"); err == nil || err.Error() != "exit status 2" {
				t.Errorf("it ends with %v", err)
			}
			if !strings.Contains(r.err.String(), "panic: nobody catches it") {
				t.Errorf("Go prints nothing: %s", &r.err)
			}
		})
	}
}

// TestCallsWithoutAnEnd end the program with the line, long before the memory of a code container is used up.
func TestCallsWithoutAnEnd(t *testing.T) {
	r := begin(t, build(t), "")
	r.gets(object{"type": "ready"})
	r.event(1, "idle", object{"car": "1", "why": "deep"})
	r.answer(r.gets(object{"type": "read"}), twoCars)
	if err := soon(t, r.ended, "the program goes on"); err == nil || err.Error() != "exit status 2" {
		t.Errorf("it ends with %v", err)
	}
	if text := r.err.String(); !strings.Contains(text, "goroutine stack exceeds 33554432-byte limit") || !strings.Contains(text, "fatal error: stack overflow") || !strings.Contains(text, "main.go:") {
		t.Errorf("it prints %.2000s", text)
	}
}

// TestAProgramEndsWithItsGame, wherever it is.
func TestAProgramEndsWithItsGame(t *testing.T) {
	program := build(t)
	r := begin(t, program, "")
	r.gets(object{"type": "ready"})
	r.event(1, "idle", object{"car": "1"})
	r.receive()
	_ = r.conn.Close()
	if err := soon(t, r.ended, "the program goes on"); err != nil || r.out.String() != "main ends in order\n" || r.err.String() != "" {
		t.Errorf("it ends with %v and prints %q and %q", err, &r.out, &r.err)
	}

	r = begin(t, program, "reads")
	r.gets(object{"type": "read", "name": "city"})
	_ = r.conn.Close()
	if err := soon(t, r.ended, "the program goes on"); err != nil || r.out.String() != "" || r.err.String() != "" {
		t.Errorf("before Run it ends with %v and prints %q and %q", err, &r.out, &r.err)
	}

	// Run in another goroutine, and a main that waits for ever.
	r = begin(t, program, "elsewhere")
	r.gets(object{"type": "ready"})
	begun := time.Now()
	_ = r.conn.Close()
	if err := soon(t, r.ended, "the program goes on"); err != nil || r.err.String() != "" {
		t.Errorf("without a main it ends with %v and prints %q, after %v", err, &r.err, time.Since(begun))
	}
}

func TestAnErrorIsAnOrdinaryError(t *testing.T) {
	var err error = &delivery.Error{Text: "the car is gone", Code: delivery.CodeUnknown}
	if err.Error() != "the car is gone" {
		t.Errorf("it says %v", err)
	}
}
