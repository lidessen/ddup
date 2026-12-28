package apps

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"strings"
)

const bplistMagic = "bplist00"

type appPlistInfo struct {
	BundleID    string
	DisplayName string
	Name        string
	Version     string
	Executable  string
}

func readAppInfoPlist(ctx context.Context, runner CmdRunner, plistPath string) (appPlistInfo, error) {
	data, err := os.ReadFile(plistPath)
	if err != nil {
		return appPlistInfo{}, err
	}
	if bytes.HasPrefix(data, []byte(bplistMagic)) {
		stdout, _, convErr := runner.Run(ctx, "plutil", []string{"-convert", "xml1", "-o", "-", plistPath}, nil)
		if convErr != nil || len(bytes.TrimSpace(stdout)) == 0 {
			return appPlistInfo{}, fmt.Errorf("convert binary plist %s: %w", plistPath, convErr)
		}
		data = stdout
	}
	dict, err := parseSimplePlistDict(data)
	if err != nil {
		return appPlistInfo{}, err
	}
	ver := dict["CFBundleShortVersionString"]
	if ver == "" {
		ver = dict["CFBundleVersion"]
	}
	return appPlistInfo{
		BundleID:    dict["CFBundleIdentifier"],
		DisplayName: dict["CFBundleDisplayName"],
		Name:        dict["CFBundleName"],
		Version:     ver,
		Executable:  dict["CFBundleExecutable"],
	}, nil
}

// parseSimplePlistDict extracts top-level string keys from an XML Info.plist.
func parseSimplePlistDict(data []byte) (map[string]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	out := make(map[string]string)
	depth := 0
	var curKey string
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "dict":
				depth++
			case "key":
				if depth == 1 {
					var k string
					if err := dec.DecodeElement(&k, &t); err == nil {
						curKey = strings.TrimSpace(k)
					}
				}
			case "string":
				if depth == 1 && curKey != "" {
					var v string
					if err := dec.DecodeElement(&v, &t); err == nil {
						out[curKey] = strings.TrimSpace(v)
					}
					curKey = ""
				}
			default:
				if depth == 1 && curKey != "" && t.Name.Local != "plist" {
					// Skip non-string value cleanly for top-level key.
					_ = dec.Skip()
					curKey = ""
				}
			}
		case xml.EndElement:
			if t.Name.Local == "dict" && depth > 0 {
				depth--
			}
		}
	}
}
