// Code copied from the core by tools/corecopy.sh. DO NOT EDIT.

// Package lang is the catalog of languages the viewer can prefer
// («Настройки» → «Языки»): ISO 639-1 codes and the checks the settings
// share.
package lang

import "slices"

// Codes are the languages offered, in the order the settings list them.
var Codes = []string{"ru", "en", "uk", "de", "fr", "es", "it", "pt", "pl", "ja", "zh", "ko"}

// Known reports whether code is in the catalog.
func Known(code string) bool { return slices.Contains(Codes, code) }

// Valid reports whether l is a list of known codes without repeats, at
// least min long.
func Valid(l []string, min int) bool {
	if len(l) < min || len(l) > len(Codes) {
		return false
	}
	seen := map[string]bool{}
	for _, c := range l {
		if !Known(c) || seen[c] {
			return false
		}
		seen[c] = true
	}
	return true
}

// Within keeps the codes of l that are in allowed, in l's order.
func Within(l, allowed []string) []string {
	ok := map[string]bool{}
	for _, c := range allowed {
		ok[c] = true
	}
	out := []string{}
	for _, c := range l {
		if ok[c] {
			out = append(out, c)
		}
	}
	return out
}

// Ordered puts the codes of l in the order of order (the viewer's
// languages); codes missing from order are dropped.
func Ordered(l, order []string) []string {
	return Within(order, l)
}

// Rank is the position of code in l, -1 when absent.
func Rank(l []string, code string) int {
	for i, c := range l {
		if c == code {
			return i
		}
	}
	return -1
}
