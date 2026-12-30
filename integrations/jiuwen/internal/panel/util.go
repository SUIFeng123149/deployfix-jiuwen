package panel

import "strings"

func indexOf(haystack, needle string) int { return strings.Index(haystack, needle) }

func splitFields(line string) []string { return strings.Fields(line) }
