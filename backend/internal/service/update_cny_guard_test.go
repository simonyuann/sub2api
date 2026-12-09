package service

import (
    "context"
    "strings"
    "testing"
)

func TestCNYBuildRejectsOfficialBinaryReplacement(t *testing.T) {
    t.Setenv("BILLING_CURRENCY", "CNY")
    svc := &UpdateService{}
    operations := []func() error{
        func() error { return svc.PerformUpdate(context.Background()) },
        svc.Rollback,
        func() error { return svc.RollbackToVersion(context.Background(), "0.2.18") },
    }
    for _, operation := range operations {
        err := operation()
        if err == nil || !strings.Contains(err.Error(), "人民币定制版") {
            t.Fatalf("official binary replacement must be blocked for CNY builds: %v", err)
        }
    }
}
