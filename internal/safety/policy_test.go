package safety

import (
	"errors"
	"testing"
)

func TestRiskOrderingAndValidation(t *testing.T) {
	if !(RiskSafe.Severity() < RiskCaution.Severity() && RiskCaution.Severity() < RiskDestructive.Severity()) {
		t.Fatalf("unexpected severity ordering: %d %d %d", RiskSafe.Severity(), RiskCaution.Severity(), RiskDestructive.Severity())
	}
	for _, r := range []Risk{RiskSafe, RiskCaution, RiskDestructive} {
		if !r.Valid() {
			t.Errorf("%q.Valid() = false", r)
		}
		if parsed, err := ParseRisk(string(r)); err != nil || parsed != r {
			t.Errorf("ParseRisk(%q) = (%q, %v)", r, parsed, err)
		}
	}
	if (Risk("unknown")).Valid() {
		t.Error("unknown risk reported valid")
	}
	if _, err := ParseRisk("wild"); !errors.Is(err, ErrInvalidRisk) {
		t.Errorf("ParseRisk(wild) = %v, want ErrInvalidRisk", err)
	}
}

func TestResolveDeletionMode(t *testing.T) {
	if got := ResolveDeletionMode(true); got != DeletionTrash {
		t.Errorf("ResolveDeletionMode(true) = %q, want trash", got)
	}
	if got := ResolveDeletionMode(false); got != DeletionPermanent {
		t.Errorf("ResolveDeletionMode(false) = %q, want permanent", got)
	}
	trashPolicy := Policy{TrashFirst: true}
	if got := trashPolicy.DeletionMode(); got != DeletionTrash {
		t.Errorf("Policy.DeletionMode() = %q, want trash", got)
	}
	permPolicy := Policy{TrashFirst: false, AllowDestructive: true}
	if got := permPolicy.DeletionMode(); got != DeletionPermanent {
		t.Errorf("Policy.DeletionMode() = %q, want permanent", got)
	}
}

func TestPolicyEvaluate(t *testing.T) {
	strict := Policy{TrashFirst: true, AllowDestructive: false}
	permissive := Policy{TrashFirst: false, AllowDestructive: true}

	cases := []struct {
		name        string
		policy      Policy
		risk        Risk
		wantAllowed bool
		wantConfirm bool
		wantMode    DeletionMode
	}{
		{"safe strict", strict, RiskSafe, true, false, DeletionTrash},
		{"caution strict", strict, RiskCaution, true, true, DeletionTrash},
		{"destructive strict", strict, RiskDestructive, false, true, DeletionTrash},
		{"safe permissive", permissive, RiskSafe, true, false, DeletionPermanent},
		{"caution permissive", permissive, RiskCaution, true, true, DeletionPermanent},
		{"destructive permissive", permissive, RiskDestructive, true, true, DeletionPermanent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec, err := tc.policy.Evaluate(tc.risk)
			if err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if dec.Risk != tc.risk {
				t.Errorf("Risk = %q, want %q", dec.Risk, tc.risk)
			}
			if dec.Allowed != tc.wantAllowed {
				t.Errorf("Allowed = %v, want %v", dec.Allowed, tc.wantAllowed)
			}
			if dec.RequiresConfirmation != tc.wantConfirm {
				t.Errorf("RequiresConfirmation = %v, want %v", dec.RequiresConfirmation, tc.wantConfirm)
			}
			if dec.DeletionMode != tc.wantMode {
				t.Errorf("DeletionMode = %q, want %q", dec.DeletionMode, tc.wantMode)
			}
		})
	}
	if _, err := strict.Evaluate(Risk("bogus")); !errors.Is(err, ErrInvalidRisk) {
		t.Errorf("Evaluate(bogus) = %v, want ErrInvalidRisk", err)
	}
}
