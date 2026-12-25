package am

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"strings"
	"text/template"

	amtemplate "github.com/prometheus/alertmanager/template"
)

// The functions of a template make values that are never written, so the cap on
// the output does not see them: `{{$a = printf "%s%s" $a $a}}` doubles its
// memory at each repeat. templateFuncs are upstream's functions and the
// printing ones of text/template with a bound on what one value may hold and
// on what an execution may handle in all.

const (
	// maxTemplateValue bounds the arguments and the result of one call.
	maxTemplateValue = 64 << 10
	// maxTemplateWork bounds the arguments and results of all calls.
	maxTemplateWork = 32 << 20
	// maxTemplateArgs bounds the arguments of one call.
	maxTemplateArgs = 64
	// maxPadding is the most digits of a width or precision in printf.
	maxPadding = 3
)

var errTemplateValue = errors.New("a value in the template is too large")

// printfVerb is a verb of a format up to its letter.
var printfVerb = regexp.MustCompile(`%[-+# 0]*[\d.*\[\]]*`)

// checkFormat refuses what makes a format write far more than its arguments:
// an argument named by its index (used many times) and a wide padding.
func checkFormat(f string) error {
	for _, v := range printfVerb.FindAllString(f, -1) {
		if strings.ContainsAny(v, "*[") {
			return errors.New("printf: * and argument indexes are not supported")
		}
		run := 0
		for _, c := range v {
			if c < '0' || c > '9' {
				run = 0
			} else if run++; run > maxPadding {
				return fmt.Errorf("printf: a width has at most %d digits", maxPadding)
			}
		}
	}
	return nil
}

// valueSize is about what v holds, counted no further than past limit: a list
// may hold the same list many times over.
func valueSize(v reflect.Value, limit int) int {
	switch v.Kind() {
	case reflect.String:
		return v.Len() + 1
	case reflect.Interface:
		if !v.IsNil() {
			return valueSize(v.Elem(), limit)
		}
	case reflect.Slice, reflect.Array:
		n := 1
		for i := 0; i < v.Len() && n <= limit; i++ {
			n += valueSize(v.Index(i), limit-n)
		}
		return n
	case reflect.Map:
		n := 1
		for it := v.MapRange(); it.Next() && n <= limit; {
			n += valueSize(it.Key(), limit-n) + valueSize(it.Value(), limit-n)
		}
		return n
	}
	// Numbers and times; the structs are the data of the group.
	return 1
}

// budget is what the functions of one execution may still handle.
type budget struct{ left int }

func (b *budget) take(n int) error {
	if b.left -= n; n > maxTemplateValue || b.left < 0 {
		return errTemplateValue
	}
	return nil
}

// guard is fn with its arguments and results bounded. The error of a call
// ends the execution: text/template turns the panic into it.
func (b *budget) guard(fn any, check func(args []reflect.Value) error) any {
	f := reflect.ValueOf(fn)
	return reflect.MakeFunc(f.Type(), func(args []reflect.Value) []reflect.Value {
		n := len(args)
		if f.Type().IsVariadic() {
			n += args[n-1].Len() - 1
		}
		if n > maxTemplateArgs {
			panic(fmt.Errorf("a function takes at most %d arguments", maxTemplateArgs))
		}
		for _, a := range args {
			if err := b.take(valueSize(a, maxTemplateValue)); err != nil {
				panic(err)
			}
		}
		if check != nil {
			if err := check(args); err != nil {
				panic(err)
			}
		}
		var out []reflect.Value
		if f.Type().IsVariadic() {
			out = f.CallSlice(args)
		} else {
			out = f.Call(args)
		}
		if err := b.take(valueSize(out[0], maxTemplateValue)); err != nil {
			panic(err)
		}
		return out
	}).Interface()
}

// product refuses a result of about a times b.
func product(a, b int) error {
	if (a+1)*(b+1) > 16*maxTemplateValue {
		return errTemplateValue
	}
	return nil
}

func templateFuncs() template.FuncMap {
	b := &budget{left: maxTemplateWork}
	fns := maps.Clone(template.FuncMap(amtemplate.DefaultFuncs))
	fns["printf"] = fmt.Sprintf
	fns["print"] = fmt.Sprint
	fns["println"] = fmt.Sprintln
	fns["html"] = template.HTMLEscaper
	fns["js"] = template.JSEscaper
	fns["urlquery"] = template.URLQueryEscaper
	checks := map[string]func(args []reflect.Value) error{
		"printf": func(args []reflect.Value) error { return checkFormat(args[0].String()) },
		"join": func(args []reflect.Value) error {
			v := args[1]
			for v.Kind() == reflect.Interface && !v.IsNil() {
				v = v.Elem()
			}
			if v.Kind() != reflect.Slice && v.Kind() != reflect.Array {
				return nil // join says what is wrong
			}
			return product(args[0].Len(), v.Len())
		},
		"reReplaceAll": func(args []reflect.Value) error { return product(args[1].Len(), args[2].Len()) },
	}
	for name, fn := range fns {
		fns[name] = b.guard(fn, checks[name])
	}
	return fns
}
