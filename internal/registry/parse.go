package registry

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

// ErrUnknownField is wrapped when strict parsing encounters an unknown key.
var ErrUnknownField = errors.New("registry: unknown field")

// DecodeYAML strictly decodes a Registry document, rejecting unknown fields
// and trailing YAML documents. It does not validate entry semantics.
func DecodeYAML(data []byte) (*Registry, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	var reg Registry
	if err := dec.Decode(&reg); err != nil {
		if errors.Is(err, io.EOF) {
			return &Registry{}, nil
		}
		return nil, fmt.Errorf("%w: %v", ErrInvalidRegistry, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: yaml: %v", ErrInvalidRegistry, err)
	} else if err == nil {
		return nil, fmt.Errorf("%w: multiple YAML documents are not allowed", ErrInvalidRegistry)
	}
	return &reg, nil
}

// ParseYAML strictly decodes and validates a Registry document.
func ParseYAML(data []byte) (*Registry, error) {
	reg, err := DecodeYAML(data)
	if err != nil {
		return nil, err
	}
	if err := reg.Validate(); err != nil {
		return nil, err
	}
	return reg, nil
}
