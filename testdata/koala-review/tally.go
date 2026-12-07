// Package tally counts words: a throwaway file for testing koala's review (do not merge).
package tally

import (
	"bufio"
	"io"
	"sort"
	"strings"
)

// Count reads r a line at a time and counts each word.
func Count(r io.Reader) map[string]int {
	counts := map[string]int{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		for _, w := range strings.Fields(sc.Text()) {
			counts[strings.ToLower(w)]++
		}
	}
	return counts
}

// Top is the n most counted words, most first.
func Top(counts map[string]int, n int) []string {
	words := make([]string, 0, len(counts))
	for w := range counts {
		words = append(words, w)
	}
	sort.Slice(words, func(i, j int) bool { return counts[words[i]] > counts[words[j]] })
	if len(words) > n {
		words = words[:n]
	}
	return words
}
