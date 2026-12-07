package httpapi

import "testing"

func TestEverySyncAccountBudgetIsLargerThanOneDevicesBudget(t *testing.T) {
	for operation, limit := range syncLimits {
		if limit.perDevice <= 0 || limit.perAccount <= limit.perDevice || limit.perIP < limit.perAccount {
			t.Errorf("%s allows %d a device, %d an account and %d an address", operation, limit.perDevice, limit.perAccount, limit.perIP)
		}
	}
}
