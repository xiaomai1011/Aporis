package experiment

import (
	"fmt"
	"strings"
	"testing"
)

func TestExtraBuiltinSumMeanStepBudget(t *testing.T) {
	out, err := Evaluate(`print(sum([1, 2, 3]), sum([1.5, 2.5]), mean([1, 2, 3, 4]), mean(2, 4, 6), mean(range(5)))`)
	if err != nil {
		t.Fatalf("normal sum/mean error: %v", err)
	}
	want := "6 4.0 2.5 4.0 2.0"
	if out != want {
		t.Fatalf("normal sum/mean = %q, want %q", out, want)
	}
	if _, err := Evaluate(`print(mean([]))`); err == nil || !strings.Contains(err.Error(), "序列为空") {
		t.Fatalf("mean([]) error = %v, want 序列为空", err)
	}
	for _, code := range []string{
		fmt.Sprintf("print(sum(range(%d)))", MaxSteps+100),
		fmt.Sprintf("print(mean(range(%d)))", MaxSteps+100),
	} {
		_, err := Evaluate(code)
		if err == nil || !strings.Contains(err.Error(), "步数上限") {
			t.Errorf("Evaluate(%q) error = %v, want 步数上限", code, err)
		}
	}
}
