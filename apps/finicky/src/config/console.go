package config

import (
	"encoding/json"
	"log/slog"
	"reflect"
	"strings"

	"github.com/dop251/goja"
)

func formatConsoleArg(arg goja.Value) string {
	et := arg.ExportType()
	if et == nil {
		return arg.String()
	}
	k := et.Kind()
	if k == reflect.Map || k == reflect.Struct || k == reflect.Ptr {
		jsonString, err := json.MarshalIndent(arg.Export(), "", "  ")
		if err == nil {
			return string(jsonString)
		}
	}
	return arg.String()
}

func GetConsoleMap() map[string]interface{} {
	logFunction := func(level string) func(call goja.FunctionCall) goja.Value {
		return func(call goja.FunctionCall) goja.Value {
			var msg string
			switch len(call.Arguments) {
			case 0:
				msg = ""
			case 1:
				msg = formatConsoleArg(call.Arguments[0])
			default:
				args := make([]string, len(call.Arguments))
				for i, arg := range call.Arguments {
					args[i] = formatConsoleArg(arg)
				}
				msg = strings.Join(args, " ")
			}
			switch level {
			case "error":
				slog.Error(msg)
			case "warn":
				slog.Warn(msg)
			default:
				slog.Info(msg)
			}
			return goja.Undefined()
		}
	}

	return map[string]interface{}{
		"log":   logFunction("info"),
		"error": logFunction("error"),
		"warn":  logFunction("warn"),
	}
}
