package primitives

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

const binaryPlistMagic = "bplist00"

// readPlist parses an XML property list. Binary plists automatically fall
// back to `plutil -convert xml1 -o -` (a standard macOS tool).
func (p *appBundlePrimitive) readPlist(ctx context.Context, plistPath string) (map[string]any, error) {
	data, err := os.ReadFile(plistPath)
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(data, []byte(binaryPlistMagic)) {
		converted, convErr := p.convertBinaryPlist(ctx, plistPath)
		if convErr != nil {
			return nil, convErr
		}
		data = converted
	}
	return parsePlistXML(data)
}

func (p *appBundlePrimitive) convertBinaryPlist(ctx context.Context, plistPath string) ([]byte, error) {
	out, err := runDirect(ctx, p.deps.ExecRunner, Command{
		Name: "plutil",
		Args: []string{"-convert", "xml1", "-o", "-", plistPath},
	})
	if err != nil {
		return nil, fmt.Errorf("binary plist %s: plutil: %s", plistPath, commandErrorDetail(err, out))
	}
	if len(bytes.TrimSpace(out.Stdout)) == 0 {
		return nil, fmt.Errorf("binary plist %s: plutil produced no output", plistPath)
	}
	return out.Stdout, nil
}

// parsePlistXML parses the XML plist subset DDUP needs (dict, array, string,
// integer, real, true/false, date, data) into Go values.
func parsePlistXML(data []byte) (map[string]any, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				return nil, fmt.Errorf("plist: empty document")
			}
			return nil, fmt.Errorf("plist xml: %w", err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if start.Name.Local == "plist" {
			continue
		}
		value, err := parsePlistValue(dec, start)
		if err != nil {
			return nil, err
		}
		m, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("plist root is %T, want dict", value)
		}
		return m, nil
	}
}

func parsePlistValue(dec *xml.Decoder, start xml.StartElement) (any, error) {
	switch start.Name.Local {
	case "dict":
		m := make(map[string]any)
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, fmt.Errorf("plist dict: %w", err)
			}
			switch t := tok.(type) {
			case xml.EndElement:
				if t.Name.Local == "dict" {
					return m, nil
				}
			case xml.StartElement:
				if t.Name.Local != "key" {
					return nil, fmt.Errorf("plist dict: expected <key>, got <%s>", t.Name.Local)
				}
				var key string
				if err := dec.DecodeElement(&key, &t); err != nil {
					return nil, fmt.Errorf("plist key: %w", err)
				}
				valStart, err := nextPlistElement(dec)
				if err != nil {
					return nil, fmt.Errorf("plist dict key %q: %w", key, err)
				}
				val, err := parsePlistValue(dec, valStart)
				if err != nil {
					return nil, fmt.Errorf("plist dict key %q: %w", key, err)
				}
				m[key] = val
			}
		}
	case "array":
		arr := make([]any, 0)
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, fmt.Errorf("plist array: %w", err)
			}
			switch t := tok.(type) {
			case xml.EndElement:
				if t.Name.Local == "array" {
					return arr, nil
				}
			case xml.StartElement:
				val, err := parsePlistValue(dec, t)
				if err != nil {
					return nil, err
				}
				arr = append(arr, val)
			}
		}
	case "string", "date", "data":
		var s string
		if err := dec.DecodeElement(&s, &start); err != nil {
			return nil, fmt.Errorf("plist %s: %w", start.Name.Local, err)
		}
		return s, nil
	case "integer":
		var s string
		if err := dec.DecodeElement(&s, &start); err != nil {
			return nil, fmt.Errorf("plist integer: %w", err)
		}
		if n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil {
			return n, nil
		}
		return strings.TrimSpace(s), nil
	case "real":
		var s string
		if err := dec.DecodeElement(&s, &start); err != nil {
			return nil, fmt.Errorf("plist real: %w", err)
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return f, nil
		}
		return strings.TrimSpace(s), nil
	case "true", "false":
		var s string
		_ = dec.DecodeElement(&s, &start)
		return start.Name.Local == "true", nil
	default:
		var s string
		if err := dec.DecodeElement(&s, &start); err != nil {
			return nil, fmt.Errorf("plist <%s>: %w", start.Name.Local, err)
		}
		return s, nil
	}
}

func nextPlistElement(dec *xml.Decoder) (xml.StartElement, error) {
	for {
		tok, err := dec.Token()
		if err != nil {
			return xml.StartElement{}, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			return t, nil
		case xml.CharData, xml.Comment:
			continue
		case xml.EndElement:
			return xml.StartElement{}, fmt.Errorf("unexpected </%s>", t.Name.Local)
		}
	}
}

func plistString(m map[string]any, key string) string {
	v, ok := m[key]
	if !ok {
		return ""
	}
	switch tv := v.(type) {
	case string:
		return strings.TrimSpace(tv)
	case int64:
		return strconv.FormatInt(tv, 10)
	case float64:
		return strconv.FormatFloat(tv, 'f', -1, 64)
	default:
		return ""
	}
}
