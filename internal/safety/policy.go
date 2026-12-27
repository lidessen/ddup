package safety

import (
	"errors"
	"fmt"
)

// Risk is a Registry risk tier.
type Risk string

const (
	RiskSafe        Risk = "safe"
	RiskCaution     Risk = "caution"
	RiskDestructive Risk = "destructive"
)

// ErrInvalidRisk is returned when a risk tier is not one of the closed set.
var ErrInvalidRisk = errors.New("safety: invalid risk tier")

// Valid reports whether r is a known risk tier.
func (r Risk) Valid() bool {
	switch r {
	case RiskSafe, RiskCaution, RiskDestructive:
		return true
	default:
		return false
	}
}

// Severity returns the ordering used to prevent risk downgrades:
// safe < caution < destructive. Unknown tiers return -1.
func (r Risk) Severity() int {
	switch r {
	case RiskSafe:
		return 0
	case RiskCaution:
		return 1
	case RiskDestructive:
		return 2
	default:
		return -1
	}
}

// ParseRisk validates and returns a Risk.
func ParseRisk(s string) (Risk, error) {
	r := Risk(s)
	if !r.Valid() {
		return "", fmt.Errorf("%w: %q", ErrInvalidRisk, s)
	}
	return r, nil
}

// DeletionMode is how a filesystem operation removes targets.
type DeletionMode string

const (
	// DeletionTrash moves targets to the macOS Trash (Trash-first default).
	DeletionTrash DeletionMode = "trash"
	// DeletionPermanent removes targets irreversibly.
	DeletionPermanent DeletionMode = "permanent"
)

// ResolveDeletionMode returns trash when trashFirst is true, else permanent.
func ResolveDeletionMode(trashFirst bool) DeletionMode {
	if trashFirst {
		return DeletionTrash
	}
	return DeletionPermanent
}

// Policy is the safety policy evaluated for each planned operation.
type Policy struct {
	// AllowDestructive permits destructive entries. Defaults to false.
	AllowDestructive bool
	// TrashFirst resolves deletions to Trash before permanent removal.
	// Defaults to true in configuration; a zero-value Policy leaves it false.
	TrashFirst bool
}

// Decision is the outcome of evaluating a risk tier under a Policy.
type Decision struct {
	Risk                 Risk
	Allowed              bool
	RequiresConfirmation bool
	DeletionMode         DeletionMode
}

// DeletionMode resolves the policy's deletion mode.
func (p Policy) DeletionMode() DeletionMode {
	return ResolveDeletionMode(p.TrashFirst)
}

// Evaluate applies the risk-tier policy. safe and caution are allowed;
// destructive is allowed only when AllowDestructive is set.
func (p Policy) Evaluate(risk Risk) (Decision, error) {
	if !risk.Valid() {
		return Decision{}, fmt.Errorf("%w: %q", ErrInvalidRisk, risk)
	}
	return Decision{
		Risk:                 risk,
		Allowed:              risk != RiskDestructive || p.AllowDestructive,
		RequiresConfirmation: risk != RiskSafe,
		DeletionMode:         p.DeletionMode(),
	}, nil
}
