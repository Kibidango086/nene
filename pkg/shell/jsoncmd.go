package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

type jsonPathSeg struct {
	key     string
	index   int
	isIndex bool
}

func parseJSONPath(p string) ([]jsonPathSeg, error) {
	p = strings.TrimSpace(p)
	if p == "" || p == "." {
		return nil, nil
	}
	p = strings.TrimPrefix(p, ".")
	var segs []jsonPathSeg
	for i := 0; i < len(p); {
		switch p[i] {
		case '.':
			i++
		case '[':
			end := strings.IndexByte(p[i:], ']')
			if end < 0 {
				return nil, fmt.Errorf("invalid path: missing ]")
			}
			inner := strings.TrimSpace(p[i+1 : i+end])
			if len(inner) >= 2 && (inner[0] == '"' || inner[0] == '\'') && inner[len(inner)-1] == inner[0] {
				segs = append(segs, jsonPathSeg{key: inner[1 : len(inner)-1]})
			} else if n, err := strconv.Atoi(inner); err == nil {
				segs = append(segs, jsonPathSeg{index: n, isIndex: true})
			} else {
				segs = append(segs, jsonPathSeg{key: inner})
			}
			i += end + 1
		default:
			start := i
			for i < len(p) && p[i] != '.' && p[i] != '[' {
				i++
			}
			segs = append(segs, jsonPathSeg{key: p[start:i]})
		}
	}
	return segs, nil
}

func jsonGet(v any, segs []jsonPathSeg) (any, bool) {
	cur := v
	for _, seg := range segs {
		if seg.isIndex {
			arr, ok := cur.([]any)
			if !ok || seg.index < 0 || seg.index >= len(arr) {
				return nil, false
			}
			cur = arr[seg.index]
		} else {
			m, ok := cur.(map[string]any)
			if !ok {
				return nil, false
			}
			next, ok := m[seg.key]
			if !ok {
				return nil, false
			}
			cur = next
		}
	}
	return cur, true
}

func jsonSet(v any, segs []jsonPathSeg, val any) (any, error) {
	if len(segs) == 0 {
		return val, nil
	}
	seg := segs[0]
	if seg.isIndex {
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("not an array at [%d]", seg.index)
		}
		if seg.index < 0 || seg.index >= len(arr) {
			return nil, fmt.Errorf("array index out of range: %d", seg.index)
		}
		if len(segs) == 1 {
			arr[seg.index] = val
			return arr, nil
		}
		next, err := jsonSet(arr[seg.index], segs[1:], val)
		if err != nil {
			return nil, err
		}
		arr[seg.index] = next
		return arr, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("not an object at %q", seg.key)
	}
	if len(segs) == 1 {
		m[seg.key] = val
		return m, nil
	}
	child, ok := m[seg.key]
	if !ok {
		return nil, fmt.Errorf("path not found: %s", seg.key)
	}
	next, err := jsonSet(child, segs[1:], val)
	if err != nil {
		return nil, err
	}
	m[seg.key] = next
	return m, nil
}

func jsonDelete(v any, segs []jsonPathSeg) (any, error) {
	if len(segs) == 0 {
		return nil, fmt.Errorf("cannot delete root")
	}
	seg := segs[0]
	if seg.isIndex {
		arr, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("not an array")
		}
		if seg.index < 0 || seg.index >= len(arr) {
			return nil, fmt.Errorf("array index out of range: %d", seg.index)
		}
		if len(segs) == 1 {
			return append(arr[:seg.index], arr[seg.index+1:]...), nil
		}
		next, err := jsonDelete(arr[seg.index], segs[1:])
		if err != nil {
			return nil, err
		}
		arr[seg.index] = next
		return arr, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("not an object")
	}
	if len(segs) == 1 {
		if _, ok := m[seg.key]; !ok {
			return nil, fmt.Errorf("key not found: %s", seg.key)
		}
		delete(m, seg.key)
		return m, nil
	}
	child, ok := m[seg.key]
	if !ok {
		return nil, fmt.Errorf("path not found: %s", seg.key)
	}
	next, err := jsonDelete(child, segs[1:])
	if err != nil {
		return nil, err
	}
	m[seg.key] = next
	return m, nil
}

func (s *Shell) readJSONInput(file string, stdin string) (any, string, string, int) {
	var raw string
	if file == "" || file == "-" {
		raw = stdin
	} else {
		data, err := s.fs.ReadString(s.resolve(file))
		if err != nil {
			return nil, "", "json: " + file + ": " + err.Error() + "\n", 1
		}
		raw = data
	}
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return nil, "", "json: invalid JSON: " + err.Error() + "\n", 1
	}
	return v, raw, "", 0
}

func prettyJSON(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}

func printJSONValue(v any) string {
	switch x := v.(type) {
	case string:
		return x + "\n"
	case nil:
		return "null\n"
	case bool:
		return strconv.FormatBool(x) + "\n"
	case float64:
		if x == float64(int64(x)) {
			return strconv.FormatInt(int64(x), 10) + "\n"
		}
		return strconv.FormatFloat(x, 'f', -1, 64) + "\n"
	default:
		return prettyJSON(v) + "\n"
	}
}

func (s *Shell) cmdJSON(_ context.Context, args []string, stdin string) (string, string, int) {
	if len(args) == 0 {
		return "", "usage: json <get|set|delete|keys|pretty> ...\n", 2
	}
	sub := args[0]
	rest := args[1:]
	jsonMode := false
	for len(rest) > 0 && (rest[0] == "--json" || rest[0] == "-j") {
		jsonMode = true
		rest = rest[1:]
	}
	switch sub {
	case "pretty", "format":
		file := ""
		if len(rest) > 0 {
			file = rest[0]
		}
		v, _, errOut, code := s.readJSONInput(file, stdin)
		if code != 0 {
			return "", errOut, code
		}
		return prettyJSON(v) + "\n", "", 0
	case "get":
		if len(rest) < 1 {
			return "", "usage: json get <path> [file]\n", 2
		}
		segs, err := parseJSONPath(rest[0])
		if err != nil {
			return "", "json: " + err.Error() + "\n", 2
		}
		file := ""
		if len(rest) > 1 {
			file = rest[1]
		}
		v, _, errOut, code := s.readJSONInput(file, stdin)
		if code != 0 {
			return "", errOut, code
		}
		got, ok := jsonGet(v, segs)
		if !ok {
			return "", "json: path not found: " + rest[0] + "\n", 1
		}
		if jsonMode {
			b, _ := json.Marshal(got)
			return string(b) + "\n", "", 0
		}
		return printJSONValue(got), "", 0
	case "keys":
		path := "."
		file := ""
		if len(rest) == 1 {
			if strings.HasPrefix(rest[0], ".") || strings.HasPrefix(rest[0], "[") {
				path = rest[0]
			} else {
				file = rest[0]
			}
		} else if len(rest) >= 2 {
			path, file = rest[0], rest[1]
		}
		segs, err := parseJSONPath(path)
		if err != nil {
			return "", "json: " + err.Error() + "\n", 2
		}
		v, _, errOut, code := s.readJSONInput(file, stdin)
		if code != 0 {
			return "", errOut, code
		}
		got, ok := jsonGet(v, segs)
		if !ok {
			return "", "json: path not found: " + path + "\n", 1
		}
		var sb strings.Builder
		switch x := got.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				sb.WriteString(k + "\n")
			}
		case []any:
			for i := range x {
				fmt.Fprintf(&sb, "%d\n", i)
			}
		default:
			return "", "json: value is not an object or array\n", 1
		}
		return sb.String(), "", 0
	case "set":
		if len(rest) < 2 {
			return "", "usage: json set <path> <value> [file]\n", 2
		}
		segs, err := parseJSONPath(rest[0])
		if err != nil {
			return "", "json: " + err.Error() + "\n", 2
		}
		var val any
		if err := json.Unmarshal([]byte(rest[1]), &val); err != nil {
			val = rest[1]
		}
		file := ""
		if len(rest) > 2 {
			file = rest[2]
		}
		v, _, errOut, code := s.readJSONInput(file, stdin)
		if code != 0 {
			return "", errOut, code
		}
		next, err := jsonSet(v, segs, val)
		if err != nil {
			return "", "json: " + err.Error() + "\n", 1
		}
		out := prettyJSON(next) + "\n"
		if file != "" && file != "-" {
			if err := s.fs.WriteString(s.resolve(file), out); err != nil {
				return "", "json: " + file + ": " + err.Error() + "\n", 1
			}
			return "", "", 0
		}
		return out, "", 0
	case "delete", "del", "rm":
		if len(rest) < 1 {
			return "", "usage: json delete <path> [file]\n", 2
		}
		segs, err := parseJSONPath(rest[0])
		if err != nil {
			return "", "json: " + err.Error() + "\n", 2
		}
		file := ""
		if len(rest) > 1 {
			file = rest[1]
		}
		v, _, errOut, code := s.readJSONInput(file, stdin)
		if code != 0 {
			return "", errOut, code
		}
		next, err := jsonDelete(v, segs)
		if err != nil {
			return "", "json: " + err.Error() + "\n", 1
		}
		out := prettyJSON(next) + "\n"
		if file != "" && file != "-" {
			if err := s.fs.WriteString(s.resolve(file), out); err != nil {
				return "", "json: " + file + ": " + err.Error() + "\n", 1
			}
			return "", "", 0
		}
		return out, "", 0
	default:
		return "", "json: unknown subcommand: " + sub + "\n", 2
	}
}

func (s *Shell) cmdJQ(_ context.Context, args []string, stdin string) (string, string, int) {
	raw := false
	var rest []string
	for _, a := range args {
		if a == "-r" || a == "--raw-output" {
			raw = true
		} else {
			rest = append(rest, a)
		}
	}
	if len(rest) == 0 {
		return "", "usage: jq [-r] <filter> [file]\n", 2
	}
	filter := rest[0]
	file := ""
	if len(rest) > 1 {
		file = rest[1]
	}
	if filter == "." {
		v, _, errOut, code := s.readJSONInput(file, stdin)
		if code != 0 {
			return "", errOut, code
		}
		return prettyJSON(v) + "\n", "", 0
	}
	if !strings.HasPrefix(filter, ".") {
		return "", "jq: only simple path filters like .a.b[0] are supported\n", 2
	}
	segs, err := parseJSONPath(filter)
	if err != nil {
		return "", "jq: " + err.Error() + "\n", 2
	}
	v, _, errOut, code := s.readJSONInput(file, stdin)
	if code != 0 {
		return "", errOut, code
	}
	got, ok := jsonGet(v, segs)
	if !ok {
		return "null\n", "", 0
	}
	if raw {
		if s, ok := got.(string); ok {
			return s + "\n", "", 0
		}
		return printJSONValue(got), "", 0
	}
	b, _ := json.Marshal(got)
	return string(b) + "\n", "", 0
}
