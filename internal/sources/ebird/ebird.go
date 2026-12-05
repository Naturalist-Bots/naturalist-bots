package ebird

import (
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/samber/lo"
	"github.com/Naturalist-Bots/naturalist-bots/internal/collectionutils"
)

const (
	EbirdNotableType string = "ebird_recentnotable"
	EbirdRecentType  string = "ebird_recent"
)

type EbirdSource struct {
	Id                  string
	Type                string `firestore:"SourceType"`
	SinkId              string
	IgnoreList          []string
	PastObservationKeys []DeduplicationKey
	Location            string

	NewObservations []EbirdObservation `firestore:"-"`
}

func NewEBirdNotableSource(location string, sinkId string, ignoreList []string) *EbirdSource {
	return newEBirdSource(EbirdNotableType, location, sinkId, ignoreList)
}

func NewEBirdRecentSource(location string, sinkId string, ignoreList []string) *EbirdSource {
	return newEBirdSource(EbirdRecentType, location, sinkId, ignoreList)
}

func newEBirdSource(t string, location string, sinkId string, ignoreList []string) *EbirdSource {
	return &EbirdSource{
		Id:                  t + "-" + uuid.NewString()[0:8],
		Type:                t,
		SinkId:              sinkId,
		IgnoreList:          ignoreList,
		PastObservationKeys: make([]DeduplicationKey, 0),
		Location:            location,

		NewObservations: make([]EbirdObservation, 0),
	}
}

func (s *EbirdSource) GetId() string {
	return s.Id
}

func (s *EbirdSource) GetSinkId() string {
	return s.SinkId
}

func (s *EbirdSource) dropExpiredObservationKeys() {
	if len(s.PastObservationKeys) == 0 {
		return
	}

	slices.SortFunc(s.PastObservationKeys, func(a DeduplicationKey, b DeduplicationKey) int {
		return a.ObservationTime.Compare(b.ObservationTime)
	})

	latest := s.PastObservationKeys[len(s.PastObservationKeys)-1].ObservationTime
	oneDayPrior := latest.Add(-24 * time.Hour)

	s.PastObservationKeys = lo.DropWhile(s.PastObservationKeys, func(t DeduplicationKey) bool { return t.ObservationTime.Before(oneDayPrior) })
}

func (s *EbirdSource) QueueNewObservations(obs []EbirdObservation) {
	for i := range obs {
		rawObservation := &obs[i].rawEbirdObservation
		dedupKey := rawObservation.DeduplicationKey()

		if lo.ContainsBy(s.PastObservationKeys, func(k DeduplicationKey) bool { return k.V1 == dedupKey.V1 }) {
			continue
		}

		normalisedComName := strings.TrimSpace(strings.Split(rawObservation.ComName, "(")[0])

		if lo.Contains(s.IgnoreList, normalisedComName) {
			continue
		}

		s.PastObservationKeys = append(s.PastObservationKeys, dedupKey)
		s.NewObservations = append(s.NewObservations, obs[i])
	}

	s.dropExpiredObservationKeys()
}

func GroupByLocation(sources []*EbirdSource) map[string][]*EbirdSource {
	return collectionutils.GroupByProperty(sources, func(s *EbirdSource) string { return s.Location })
}
