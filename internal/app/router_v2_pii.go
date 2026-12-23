package app

import (
	"regexp"
)

var (
	routerPIIEmail = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	routerPIIIBAN  = regexp.MustCompile(`\bTR\d{24}\b`)
	routerPIITCKN  = regexp.MustCompile(`(?i)\b(tckn|tc\s*kimlik(?:\s*no)?|tcno)\s*[:#]?\s*\d{11}\b`)
	// The trailing \b stops the phone rule from matching inside a longer digit
	// run, where it would only redact a fragment.
	routerPIPhone = regexp.MustCompile(`(?:\+?90[\s\-]?)?0?5\d{2}[\s\-]?\d{3}[\s\-]?\d{2}[\s\-]?\d{2}\b`)
	routerPICard  = regexp.MustCompile(`\b\d(?:[ \-]?\d){12,18}\b`)
)

// minimizePII redacts direct identifiers that can appear in a free-text reason
// or audit value. It is deliberately shape-based, not a classifier, so it never
// rewrites arbitrary prose and cannot silently change a decision token.
func minimizePII(s string) string {
	if s == "" {
		return s
	}
	s = routerPIIEmail.ReplaceAllString(s, "[pii:email]")
	s = routerPIIIBAN.ReplaceAllString(s, "[pii:iban]")
	s = routerPIITCKN.ReplaceAllString(s, "$1: [pii:id]")
	// Card before phone: a card is a long digit run, and the phone rule would
	// otherwise consume part of it before the Luhn check ever sees it.
	s = routerPICard.ReplaceAllStringFunc(s, func(m string) string {
		digits := make([]byte, 0, len(m))
		for i := 0; i < len(m); i++ {
			if m[i] >= '0' && m[i] <= '9' {
				digits = append(digits, m[i])
			}
		}
		if routerLuhn(string(digits)) {
			return "[pii:card]"
		}
		return m
	})
	s = routerPIPhone.ReplaceAllString(s, "[pii:phone]")
	return s
}

func routerLuhn(digits string) bool {
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum, alt := 0, false
	for i := len(digits) - 1; i >= 0; i-- {
		c := digits[i]
		if c < '0' || c > '9' {
			return false
		}
		n := int(c - '0')
		if alt {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

// redactRouterDecision minimizes free-text receipt fields. Structured ids and
// hashes are left alone so chain verification still points at the same inputs.
func redactRouterDecision(d RouterDecision) RouterDecision {
	d.Selected = minimizePII(d.Selected)
	d.Reason = minimizePII(d.Reason)
	d.JEVChoice = minimizePII(d.JEVChoice)
	d.Fallback = minimizePII(d.Fallback)
	d.Stage = minimizePII(d.Stage)
	d.PlanID = minimizePII(d.PlanID)
	d.Outcome = minimizePII(d.Outcome)
	d.Feedback = minimizePII(d.Feedback)
	d.NextCandidate = minimizePII(d.NextCandidate)
	if len(d.Candidates) > 0 {
		out := make([]string, len(d.Candidates))
		for i, c := range d.Candidates {
			out[i] = minimizePII(c)
		}
		d.Candidates = out
	}
	return d
}

func routerPIIProfile() string {
	if !routerV2Enabled() {
		return "off"
	}
	return "minimize"
}
