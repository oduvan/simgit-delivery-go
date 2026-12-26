package delivery

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"
)

// library is the import path of this package.
const library = "github.com/oduvan/simgit-delivery-go"

// longest is how many bytes of a text about a failure are sent.
const longest = 10_000

// failure is what went wrong in the player's code, as Go prints it, and where.
type failure struct {
	text string
	file string // as the player knows it, or nothing when nobody can tell
	line int64
}

// told describes the panic that is going on. The deferred function that recovered it calls this, because the
// calls that led to the panic are still there then.
//
// The calls begin where it happened and end at the player's own code: how the library called the handler
// is left out. When nothing in it is known to be the player's, all of it is there: more, never less.
func told(why any) failure {
	var f failure
	var asked *Error
	err, _ := why.(error)
	ours := errors.As(err, &asked) // then the calls inside of the library say nothing to a player
	all := stack(2)
	learn(all)
	all = beforePanic(all)
	last := len(all)
	for i := len(all) - 1; i >= 0; i-- {
		if where(all[i]) != "" {
			last = i + 1
			break
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "panic: %s\n\ngoroutine %d [running]:", value(why), goroutine())
	for _, one := range all[:last] {
		file, line := where(one), int64(one.Line)
		if file == "" {
			file = one.File
		} else if f.file == "" {
			f.file, f.line = file, line
		}
		if one.Function == library+".Try" || ours && packageOf(one.Function) == library {
			continue
		}
		fmt.Fprintf(&b, "\n%s(...)\n\t%s:%d", one.Function, file, line)
	}
	f.text = shortened(b.String())
	return f
}

// beforePanic takes the calls that led to the newest panic. A panic calls the deferred functions, so everything
// that is newer than it is about the panic itself.
func beforePanic(all []runtime.Frame) []runtime.Frame {
	panics := func(one runtime.Frame) bool {
		return one.Function == "runtime.gopanic" || one.Function == "runtime.sigpanic" || strings.HasPrefix(one.Function, "runtime.goPanic") || strings.HasPrefix(one.Function, "runtime.panic")
	}
	for {
		i := slices.IndexFunc(all, panics)
		if i < 0 {
			return all
		}
		for i < len(all) && panics(all[i]) {
			i++
		}
		all = all[i:]
		if len(all) == 0 || all[0].Function != library+".Try.func1" {
			return all
		}
		// Try only passed it on.
	}
}

// value is what a panic says, as Go prints it.
func value(why any) (text string) {
	defer func() {
		if recover() != nil { // the player's own Error or String failed
			text = fmt.Sprintf("a %T, and it cannot be printed", why)
		}
	}()
	switch v := why.(type) {
	case error:
		return v.Error()
	case fmt.Stringer:
		return v.String()
	case string:
		return v
	}
	return fmt.Sprintf("%T(%+v)", why, why)
}

// shortened leaves out the middle of a text that is too long.
func shortened(t string) string {
	t = strings.ToValidUTF8(t, "\uFFFD")
	if len(t) <= longest {
		return t
	}
	head, tail := longest/2, len(t)-longest/2
	for !utf8.RuneStart(t[head]) {
		head--
	}
	for !utf8.RuneStart(t[tail]) {
		tail++
	}
	return fmt.Sprintf("%s\n... %d bytes are left out here ...\n%s", t[:head], tail-head, t[tail:])
}

// ---------------------------------------------------------------- where

// stack is who called whom, the newest call first, without the newest skip.
func stack(skip int) []runtime.Frame {
	counters := make([]uintptr, 200)
	counters = counters[:runtime.Callers(skip+1, counters)]
	var all []runtime.Frame
	for frames := runtime.CallersFrames(counters); ; {
		one, more := frames.Next()
		if one.Function != "" {
			all = append(all, one)
		}
		if !more {
			return all
		}
	}
}

// caller is the place in the player's code that called the library, or nothing when nobody can tell.
func caller() (file string, line int64) {
	all := stack(2)
	learn(all)
	for _, one := range all {
		if file := where(one); file != "" {
			return file, int64(one.Line)
		}
	}
	return "", 0
}

// Whose code a call is in, and in which file of the player's repository.
//
// The name of a function does not say it alone. When Go puts a function into the one that calls it, what
// is written inside of it gets the name of the caller: main.main.Handlers.Idle.func2 is code of this
// library. So the folder of the file counts. It is that of the machine that built the program, or, with
// -trimpath, one that begins with the name of the module. In both cases every file of the player is
// below the folder of the package main.

// here is the folder of this library.
var here = func() string {
	_, file, _, _ := runtime.Caller(0)
	return path.Dir(file)
}()

// home is the folder of the package main, when it is known. The first call that main makes shows it.
var home atomic.Pointer[string]

// learn looks for the folder of the package main.
func learn(all []runtime.Frame) {
	if home.Load() != nil {
		return
	}
	for _, one := range all {
		// Only a function with a plain name is surely written where it says.
		if name, ok := strings.CutPrefix(one.Function, "main."); ok && !strings.Contains(name, ".") && path.Base(one.File) != "_testmain.go" {
			folder := path.Dir(one.File)
			home.CompareAndSwap(nil, &folder)
			return
		}
	}
}

// where is the file of a call as the player knows it, with its folders, such as lib/route/route.go. It is
// nothing when the call is not in the player's code.
func where(call runtime.Frame) string {
	if path.Dir(call.File) == here && !strings.HasSuffix(call.File, "_test.go") {
		return ""
	}
	if home := home.Load(); home != nil {
		if below, mine := strings.CutPrefix(call.File, *home+"/"); mine {
			return below
		}
		return ""
	}
	// Nobody knows yet where main is, as in the player's own tests. Then the name has to do.
	of, module := packageOf(call.Function), module()
	if of == "main" || module != "" && (of == module || of == module+"_test") {
		return path.Base(call.File)
	}
	if below, mine := strings.CutPrefix(of, module+"/"); mine && module != "" {
		return path.Join(below, path.Base(call.File))
	}
	return ""
}

// packageOf is the import path of a function, such as town/lib/route of town/lib/route.(*Plan).Next.func1. Go
// writes a point in the last part of the path as %2e.
func packageOf(function string) string {
	last := strings.LastIndexByte(function, '/') + 1
	name, _, _ := strings.Cut(function[last:], ".")
	if plain, err := url.PathUnescape(name); err == nil {
		name = plain
	}
	return function[:last] + name
}

// module is the module of the program, as its go.mod names it.
var module = sync.OnceValue(func() string {
	if built, ok := debug.ReadBuildInfo(); ok {
		return built.Main.Path
	}
	return ""
})
