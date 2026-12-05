// Command taxonomycheck checks every embedded ignore-list entry against the live eBird
// taxonomy and prints a Markdown report of unknown names. It exits 1 if any are found.
//
//	EBIRD_API_KEY=... go run ./tools/taxonomycheck
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/ignorelist"
)

func main() {
	key := os.Getenv("EBIRD_API_KEY")
	if key == "" {
		fmt.Fprintln(os.Stderr, "EBIRD_API_KEY is required")
		os.Exit(2)
	}
	tax, err := fetchTaxonomy(key)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	reg, err := ignorelist.Embedded()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	found := false
	for _, name := range reg.Names() {
		unknown := ignorelist.Unknown(reg.Entries(name), tax)
		if len(unknown) == 0 {
			continue
		}
		if !found {
			fmt.Println("These ignore-list entries don't match any eBird taxonomy name or species code.")
			fmt.Println("They were probably renamed in a taxonomy update; until they're fixed, those species will be posted.")
			fmt.Println()
		}
		found = true
		fmt.Printf("### lists/ebird/%s.txt\n\n", name)
		for _, u := range unknown {
			fmt.Printf("- %s\n", u)
		}
		fmt.Println()
	}
	if found {
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "all entries match the taxonomy (%d taxa)\n", len(tax))
}

func fetchTaxonomy(key string) ([]ignorelist.TaxonEntry, error) {
	req, err := http.NewRequest(http.MethodGet, "https://api.ebird.org/v2/ref/taxonomy/ebird?fmt=json", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-eBirdApiToken", key)
	resp, err := (&http.Client{Timeout: 2 * time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("taxonomy: HTTP %d: %s", resp.StatusCode, b)
	}
	var tax []ignorelist.TaxonEntry
	if err := json.NewDecoder(resp.Body).Decode(&tax); err != nil {
		return nil, err
	}
	if len(tax) < 1000 {
		return nil, fmt.Errorf("taxonomy suspiciously small: %d entries", len(tax))
	}
	return tax, nil
}
