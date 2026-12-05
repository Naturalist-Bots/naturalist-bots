package ebird

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Naturalist-Bots/naturalist-bots/internal/secrets"
	"github.com/samber/lo"
)

type EbirdRemote struct {
	ApiKey string
	client *http.Client
}

func NewEbirdRemote(ctx context.Context, r *secrets.Resolver, apiKeySecret string) (*EbirdRemote, error) {
	apiKey, err := r.Resolve(ctx, apiKeySecret)
	if err != nil {
		return nil, err
	}
	return &EbirdRemote{
		ApiKey: apiKey,
		client: &http.Client{Timeout: 5 * time.Second},
	}, nil
}

func (r *EbirdRemote) LoadNotableObservations(location string) ([]EbirdObservation, error) {
	url := fmt.Sprintf("https://api.ebird.org/v2/data/obs/%s/recent/notable?back=1&detail=full", location)
	return r.loadObservations(url)
}

func (r *EbirdRemote) LoadRecentObservations(location string) ([]EbirdObservation, error) {
	url := fmt.Sprintf("https://api.ebird.org/v2/data/obs/%s/recent?back=1&detail=full", location)
	return r.loadObservations(url)
}

func (r *EbirdRemote) loadObservations(url string) ([]EbirdObservation, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-eBirdApiToken", r.ApiKey)

	res, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}

	var target []rawEbirdObservation
	json.NewDecoder(res.Body).Decode(&target)

	slices.SortFunc(target, func(a rawEbirdObservation, b rawEbirdObservation) int {
		return strings.Compare(a.ObsDt, b.ObsDt)
	})

	return lo.Map(
			target,
			func(e rawEbirdObservation, _ int) EbirdObservation {
				return EbirdObservation{rawEbirdObservation: e}
			}),
		nil
}
