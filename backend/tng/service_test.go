package tng

import (
	"reflect"
	"testing"
	"time"
)

func Test_calculatePercentSurchargeAmount(t *testing.T) {
	type args struct {
		txn       float64
		tax       float64
		surcharge float64
	}
	tests := []struct {
		name string
		args args
		want TaxCalculation
	}{
		{
			name: "Test based on defined value",
			args: args{txn: 5, surcharge: 6, tax: 5},
			want: TaxCalculation{
				surcharge:       0.22,
				surchargeAmt:    0.27,
				surchargeTaxAmt: 0.02,
				parkingAmt:      4.49,
				parkingTaxAmt:   0.22,
			},
		},
		{
			name: "Test 0 surchage with amount 5",
			args: args{txn: 5, surcharge: 0, tax: 5},
			want: TaxCalculation{
				surcharge:       0.24,
				surchargeAmt:    0.00,
				surchargeTaxAmt: 0.00,
				parkingAmt:      4.76,
				parkingTaxAmt:   0.24,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := calculatePercentSurchargeAmount(tt.args.txn, tt.args.tax, tt.args.surcharge); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("calculatePercentSurchargeAmount() = %v, want %v", got, tt.want)
			}
		})
	}
}

func Test_calculateExactSurchargeAmount(t *testing.T) {
	type args struct {
		txn       float64
		tax       float64
		surcharge float64
	}
	tests := []struct {
		name string
		args args
		want TaxCalculation
	}{
		{
			name: "Test based on defined value",
			args: args{txn: 5, tax: 5, surcharge: 0.10},
			want: TaxCalculation{
				surcharge:       0.10,
				surchargeAmt:    0.10,
				surchargeTaxAmt: 0.00,
				parkingAmt:      4.67,
				parkingTaxAmt:   0.23,
			},
		},
		{
			name: "Test 0 surchage with amount 5",
			args: args{txn: 5, surcharge: 0, tax: 5},
			want: TaxCalculation{
				surcharge:       0.00,
				surchargeAmt:    0.00,
				surchargeTaxAmt: 0.00,
				parkingAmt:      4.76,
				parkingTaxAmt:   0.24,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := calculateExactSurchargeAmount(tt.args.txn, tt.args.tax, tt.args.surcharge); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("calculateExactSurchargeAmount() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestResponseCode(t *testing.T) {
	ok := map[string]any{"response": map[string]any{"body": map[string]any{"responseInfo": map[string]any{"responseCode": "000"}}}}
	if code, _, err := responseCode(ok); err != nil || code != "000" {
		t.Fatal(code, err)
	}
	// Gateway errors and other replies without the envelope must not panic.
	for _, bad := range []map[string]any{nil, {"message": "Service unavailable"}, {"response": "x"}, {"response": map[string]any{"body": nil}}} {
		if _, _, err := responseCode(bad); err == nil {
			t.Fatalf("want error for %v", bad)
		}
	}
}

// A missing or bad sshKey used to leave a nil signer that panicked in Sign.
func TestBadKeyIsAnError(t *testing.T) {
	c := Config{}
	if err := c.VoidTransaction("WSIM1", "1", ""); err == nil {
		t.Fatal("want error for missing sshKey")
	}
	if _, _, _, err := c.PerformTransaction("", "", "WSIM1", "1", "2", time.Now(), 1); err == nil {
		t.Fatal("want error for missing sshKey")
	}
}
