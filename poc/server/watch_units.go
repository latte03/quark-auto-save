package server

import (
	"fmt"

	"qas-poc/quark"
)

type watchSkipUnits struct {
	unitKeys map[string]bool
}

func (s watchSkipUnits) Contains(season, episode int) bool {
	if season < 1 {
		season = 1
	}
	return s.unitKeys[formatWatchSkipUnit(season, episode)]
}

func parseWatchSkipUnits(spec string) (watchSkipUnits, error) {
	return parseWatchSkipUnitsForSeason(spec, 1)
}

func parseWatchSkipUnitsForSeason(spec string, season int) (watchSkipUnits, error) {
	units, err := quark.ParseSkipUnits(spec, season)
	if err != nil {
		return watchSkipUnits{}, err
	}
	out := watchSkipUnits{unitKeys: map[string]bool{}}
	for _, unit := range units {
		out.unitKeys[unit] = true
	}
	return out, nil
}

func (s watchSkipUnits) values() []string {
	out := make([]string, 0, len(s.unitKeys))
	for unit := range s.unitKeys {
		out = append(out, unit)
	}
	return out
}

func formatWatchSkipUnit(season, episode int) string {
	return fmt.Sprintf("S%02dE%02d", season, episode)
}
