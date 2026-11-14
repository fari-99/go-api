package invoices

import (
	"strings"
	"testing"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"

	"go-api/modules/models"
)

func dec(s string) decimal.NullDecimal {
	if s == "" {
		return decimal.NullDecimal{}
	}
	return decimal.NewNullDecimal(decimal.RequireFromString(s))
}

func TestResendAndReplaceRules(t *testing.T) {
	cases := []struct {
		status        string
		resends       int
		resend        bool
		replace       bool
		reasonContain string
	}{
		{models.StatusNew, 0, false, false, "being processed"},
		{models.StatusProcessing, 0, false, false, "being processed"},
		{models.StatusExtracted, 0, false, false, "Ask finance to return it"},
		{models.StatusNeedReview, 0, false, false, "Ask finance to return it"},
		{models.StatusError, 0, true, true, ""},
		{models.StatusError, 2, true, true, ""},
		{models.StatusError, 3, false, true, "contact our admin"},
		{models.StatusSentToHospital, 0, true, true, ""},
		{models.StatusSentToInsurance, 0, false, false, "sent to insurance"},
	}
	for _, c := range cases {
		r := CanResend(c.status, c.resends)
		if r.Allowed != c.resend {
			t.Errorf("CanResend(%s, %d) = %v, want %v", c.status, c.resends, r.Allowed, c.resend)
		}
		if !r.Allowed && !strings.Contains(r.Reason, c.reasonContain) {
			t.Errorf("CanResend(%s, %d) reason %q does not mention %q", c.status, c.resends, r.Reason, c.reasonContain)
		}
		if got := CanReplace(c.status).Allowed; got != c.replace {
			t.Errorf("CanReplace(%s) = %v, want %v", c.status, got, c.replace)
		}
	}
}

func TestFinanceTransitions(t *testing.T) {
	for _, s := range []string{models.StatusExtracted, models.StatusNeedReview, models.StatusError} {
		if !CanEditOrMoveOn(s) || !CanReprocess(s) {
			t.Errorf("%s should allow finance actions", s)
		}
	}
	for _, s := range []string{models.StatusNew, models.StatusProcessing, models.StatusSentToHospital, models.StatusSentToInsurance} {
		if CanEditOrMoveOn(s) || CanReprocess(s) {
			t.Errorf("%s should not allow finance actions", s)
		}
	}
	if !CanReopen(models.StatusSentToInsurance) || CanReopen(models.StatusNeedReview) {
		t.Error("reopen is only for sent_to_insurance")
	}
}

func TestCheckAmounts(t *testing.T) {
	one := decimal.NewFromInt(1)
	if c := CheckAmounts(dec("12500000"), dec("2500000"), dec("10000000"), one); !c.Consistent {
		t.Errorf("consistent amounts rejected: %+v", c)
	}
	if c := CheckAmounts(dec("100.00"), dec("40"), dec("60.50"), one); !c.Consistent {
		t.Errorf("within tolerance rejected: %+v", c)
	}
	if c := CheckAmounts(dec("100"), dec("40"), dec("50"), one); c.Consistent || c.Problem == "" {
		t.Errorf("inconsistent amounts accepted: %+v", c)
	}
	if c := CheckAmounts(dec("100"), dec("140"), dec("0"), one); c.Consistent {
		t.Errorf("payment > total accepted: %+v", c)
	}
	if c := CheckAmounts(dec("100"), dec(""), dec(""), one); len(c.Missing) != 2 || c.Missing[0] != "outstanding" {
		t.Errorf("missing amounts not reported: %+v", c)
	}
}

func TestPortalMessages(t *testing.T) {
	msg := "Wrong document"
	code := "pdf_unreadable"
	cases := []struct {
		inv  models.Invoice
		want string
	}{
		{models.Invoice{Status: models.StatusNeedReview, Reasons: pq.StringArray{"unknown_format"}}, "Unknown invoice format for this hospital."},
		{models.Invoice{Status: models.StatusError, ErrorCode: &code}, "The file couldn't be opened."},
		{models.Invoice{Status: models.StatusError}, "Processing failed. Please use Resend."},
		{models.Invoice{Status: models.StatusSentToHospital, ReturnMessage: &msg}, "Returned by finance: Wrong document."},
		{models.Invoice{Status: models.StatusExtracted}, "Read successfully. Waiting for finance."},
		{models.Invoice{Status: models.StatusSentToInsurance}, "Confirmed and sent to insurance."},
	}
	for _, c := range cases {
		got := PortalMessages(&c.inv)
		if len(got) == 0 || !strings.HasPrefix(got[0], c.want) {
			t.Errorf("PortalMessages(%s) = %v, want prefix %q", c.inv.Status, got, c.want)
		}
	}
	two := PortalMessages(&models.Invoice{Status: models.StatusNeedReview, Reasons: pq.StringArray{"low_confidence", "outstanding_derived"}})
	if len(two) != 2 {
		t.Errorf("each reason should get its message, got %v", two)
	}
	for code := range OfficeReasonDetails {
		if _, ok := PortalReasonMessages[code]; !ok {
			t.Errorf("reason %s has no portal message", code)
		}
	}
}
