package indexer

import (
	"fmt"
	"testing"
)

func TestSearchQueriesExplicit(t *testing.T) {
	q := SearchRequest{Text: "Show", AltTitles: []string{"Шоу"}, Season: 3,
		Queries: []string{"Show 3rd Season", "show 3rd season", "Show S3", " ", "a", "b", "c", "d", "e"}}
	if got := fmt.Sprintf("%q", searchQueries(q)); got != `["Show 3rd Season" "Show S3" "a" "b" "c" "d"]` {
		t.Fatalf("queries %s", got)
	}
	q.Queries = nil
	if got := fmt.Sprintf("%q", searchQueries(q)); got != `["Show" "Шоу"]` {
		t.Fatalf("titles %s", got)
	}
}
