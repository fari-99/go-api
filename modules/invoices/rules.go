package invoices

import (
	"fmt"

	"github.com/shopspring/decimal"

	"go-api/modules/models"
)

// Workflow rules (PRD §7). Pure functions, unit-tested in rules_test.go.

const MaxResendsPerVersion = 3

var StatusLabels = map[string]string{
	models.StatusNew:             "New",
	models.StatusProcessing:      "In progress",
	models.StatusExtracted:       "Extracted",
	models.StatusNeedReview:      "Need review",
	models.StatusError:           "Error",
	models.StatusSentToHospital:  "Returned to hospital",
	models.StatusSentToInsurance: "Sent to insurance",
}

// ReturnCategories are the reasons finance picks when returning a file (§8.2).
var ReturnCategories = map[string]string{
	"wrong_document":           "Wrong document",
	"unreadable":               "Unreadable",
	"corrected_invoice_needed": "Corrected invoice needed",
	"other":                    "Other",
}

// Action availability with the reason shown on a disabled button (§7.3).
type Action struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
}

func hospitalActionBlocked(status string) string {
	switch status {
	case models.StatusNew, models.StatusProcessing:
		return "The file is being processed."
	case models.StatusExtracted, models.StatusNeedReview:
		return "With finance for review. Ask finance to return it if you need to change the file."
	case models.StatusSentToInsurance:
		return "Already confirmed and sent to insurance."
	}
	return ""
}

// CanResend: only in error and sent_to_hospital, at most 3 times per PDF version.
func CanResend(status string, resendCount int) Action {
	if reason := hospitalActionBlocked(status); reason != "" {
		return Action{Reason: reason}
	}
	if resendCount >= MaxResendsPerVersion {
		return Action{Reason: fmt.Sprintf("This file was already resent %d times. Please contact our admin.", MaxResendsPerVersion)}
	}
	return Action{Allowed: true}
}

// CanReplace: only in error and sent_to_hospital.
func CanReplace(status string) Action {
	if reason := hospitalActionBlocked(status); reason != "" {
		return Action{Reason: reason}
	}
	return Action{Allowed: true}
}

// Finance actions (§7.2).
func CanEditOrMoveOn(status string) bool {
	return status == models.StatusExtracted || status == models.StatusNeedReview || status == models.StatusError
}

func CanReprocess(status string) bool { return CanEditOrMoveOn(status) }

func CanReopen(status string) bool { return status == models.StatusSentToInsurance }

// ConfirmCheck validates the amounts finance confirms (§8.2 step 5): all three
// present, non-negative, and total − payment = outstanding within tolerance.
// A failing check is allowed only with an override note; missing amounts never.
type ConfirmCheck struct {
	Missing    []string
	Consistent bool
	Problem    string
}

func CheckAmounts(total, payment, outstanding decimal.NullDecimal, tolerance decimal.Decimal) ConfirmCheck {
	var check ConfirmCheck
	for name, v := range map[string]decimal.NullDecimal{"total": total, "payment": payment, "outstanding": outstanding} {
		if !v.Valid {
			check.Missing = append(check.Missing, name)
		}
	}
	if len(check.Missing) > 0 {
		sortStrings(check.Missing)
		return check
	}

	t, p, o := total.Decimal, payment.Decimal, outstanding.Decimal
	switch {
	case t.IsNegative() || p.IsNegative() || o.IsNegative():
		check.Problem = "an amount is negative"
	case p.GreaterThan(t):
		check.Problem = "payment is greater than total"
	case o.GreaterThan(t):
		check.Problem = "outstanding is greater than total"
	case t.Sub(p).Sub(o).Abs().GreaterThan(tolerance):
		check.Problem = fmt.Sprintf("total − payment = %s, but outstanding is %s", t.Sub(p).StringFixed(2), o.StringFixed(2))
	default:
		check.Consistent = true
	}
	return check
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// --- messages (§7.4) -----------------------------------------------------------

// PortalReasonMessages are the generic texts hospital users see. Only the
// unknown_format text is final. The Python engine has the same table for Test.
var PortalReasonMessages = map[string]string{
	"unknown_format":          "Unknown invoice format for this hospital. The invoice has been saved and queued for manual review. Please contact our admin so your invoice format can be set up.",
	"missing_field":           "We couldn't read the total or the payment amount. Our finance team is checking it.",
	"amounts_inconsistent":    "The total, payment and outstanding amounts don't add up. Our finance team is checking it.",
	"ambiguous_values":        "We found more than one possible total or payment. Our finance team is checking it.",
	"outstanding_derived":     "The outstanding amount isn't printed on the invoice. Our finance team is checking it.",
	"low_confidence":          "Part of the invoice is hard to read. Our finance team is checking it.",
	"amount_out_of_range":     "An amount on the invoice looks invalid. Our finance team is checking it.",
	"number_format_ambiguous": "The amounts use mixed number formats. Our finance team is checking it.",
	"always_review":           "Our finance team is checking it.",
	"declared_mismatch":       "The amounts you entered differ from the invoice. Our finance team is checking it.",
	"pdf_unreadable":          "The file couldn't be opened. It may be damaged or password-protected. Please replace it.",
	"processing_failed":       "Processing failed. Please use Resend. If it fails again, contact our admin.",
}

// OfficeReasonDetails are the detailed explanations finance sees (§9.7).
var OfficeReasonDetails = map[string]string{
	"unknown_format":          "No wording for total or payment was found anywhere on the invoice. Add the hospital's wording, then re-process.",
	"missing_field":           "Wording for total or payment was found, but no amount could be paired with it.",
	"amounts_inconsistent":    "Outstanding candidates exist, but no total / payment / outstanding combination adds up. Check for a split payment or an OCR slip.",
	"ambiguous_values":        "More than one combination adds up (or several totals or payments without an outstanding amount). The PDF may hold more than one invoice.",
	"outstanding_derived":     "Outstanding is not printed; it was calculated as total − payment, so the two read amounts are not cross-checked. Check them closely.",
	"low_confidence":          "A chosen value was read with OCR confidence below the threshold, or from text-only (watermark) OCR.",
	"amount_out_of_range":     "A negative amount, payment or outstanding above total, or more than one currency.",
	"number_format_ambiguous": "The chosen amounts use different number formats (1.250.000,00 vs 1,250,000.00).",
	"always_review":           "This hospital is set to always review.",
	"declared_mismatch":       "The amounts the hospital typed on upload differ from the ones read.",
	"pdf_unreadable":          "The PDF could not be opened (damaged or password-protected).",
	"processing_failed":       "Processing failed after retries (OCR or storage problem).",
}

// PortalMessages returns what a hospital user sees for a file.
func PortalMessages(inv *models.Invoice) []string {
	switch inv.Status {
	case models.StatusSentToHospital:
		msg := ""
		if inv.ReturnMessage != nil {
			msg = *inv.ReturnMessage
		}
		return []string{fmt.Sprintf("Returned by finance: %s.", msg)}
	case models.StatusError:
		code := "processing_failed"
		if inv.ErrorCode != nil {
			code = *inv.ErrorCode
		}
		return []string{PortalReasonMessages[code]}
	case models.StatusNeedReview:
		out := []string{}
		for _, r := range inv.Reasons {
			if m, ok := PortalReasonMessages[r]; ok {
				out = append(out, m)
			}
		}
		return out
	case models.StatusExtracted:
		return []string{"Read successfully. Waiting for finance."}
	case models.StatusSentToInsurance:
		return []string{"Confirmed and sent to insurance."}
	}
	return []string{}
}
