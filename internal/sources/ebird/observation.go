package ebird

import (
	"fmt"
	"net/url"
	"time"
)

type EbirdObservation struct {
	rawEbirdObservation rawEbirdObservation
}

func (e *EbirdObservation) Title() string {
	r := e.rawEbirdObservation
	return fmt.Sprintf("%s | %s, %s", r.ComName, r.Subnational2Name, r.Subnational1Name)
}

func (e *EbirdObservation) Observer() string {
	return e.rawEbirdObservation.UserDisplayName
}

func (e *EbirdObservation) Location() string {
	return e.rawEbirdObservation.LocName
}

func (e *EbirdObservation) DateString() string {
	return e.rawEbirdObservation.ObsDt
}

func (e *EbirdObservation) IsConfirmed() bool {
	return e.rawEbirdObservation.ObsValid
}

func (e *EbirdObservation) URL() *url.URL {
	base, _ := url.Parse("https://ebird.org/checklist/")
	return base.JoinPath(e.rawEbirdObservation.SubId)
}

type rawEbirdObservation struct {
	SpeciesCode      string
	ComName          string
	SciName          string
	LocId            string
	LocName          string
	Subnational2Code string
	Subnational2Name string
	Subnational1Code string
	Subnational1Name string
	CountryCode      string
	CountryName      string
	UserDisplayName  string
	SubId            string
	ObsId            string
	ChecklistId      string
	FirstName        string
	LastName         string
	LocID            string
	ObsDt            string
	HowMany          int
	ObsValid         bool

	// "lat": 41.2833266,
	// "lng": -74.5262526,
	// "obsReviewed": false,
	// "locationPrivate": false,
	// "obsDt": "2017-08-23 10:11",
	// "presenceNoted": false,
	// "hasComments": false,
	// "hasRichMedia": false,
}

type DeduplicationKey struct {
	ObservationTime time.Time
	V1              string
}

func (r *rawEbirdObservation) DeduplicationKey() DeduplicationKey {
	obsTime, err := time.Parse("2006-01-02 15:04", r.ObsDt)

	if err != nil {
		panic(err)
	}

	return DeduplicationKey{
		ObservationTime: obsTime,
		V1:              r.SpeciesCode + r.Subnational2Name + r.ObsDt[:10],
	}
}
