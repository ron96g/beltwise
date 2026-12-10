package ui

import (
	"sort"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The API server's list order is unspecified (a cache list is a map walk), so every list the console renders is sorted
// here: a polling console would otherwise reshuffle its rows on every refresh. Both orders are a *total* order —
// creation time, then name ascending — so ties are stable and a refresh is identical.

// metaObject is a pointer to a resource with object metadata.
type metaObject[T any] interface {
	*T
	metav1.Object
}

// chronological sorts resources oldest first, by creation time then name (ascending).
func chronological[T any, P metaObject[T]](items []T) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := P(&items[i]), P(&items[j])
		ta, tb := a.GetCreationTimestamp(), b.GetCreationTimestamp()
		if !ta.Equal(&tb) {
			return ta.Before(&tb)
		}
		return a.GetName() < b.GetName()
	})
}

// newestFirst sorts resources newest first, by creation time descending then name (ascending).
func newestFirst[T any, P metaObject[T]](items []T) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := P(&items[i]), P(&items[j])
		ta, tb := a.GetCreationTimestamp(), b.GetCreationTimestamp()
		if !ta.Equal(&tb) {
			return tb.Before(&ta)
		}
		return a.GetName() < b.GetName()
	})
}
