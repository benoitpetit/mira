package benchmark

import "math/rand"

const SyntheticV1GeneratorVersion = "synthetic-v1"

func GenerateSyntheticV1(seed int64) (Dataset, error) {
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // G404: synthetic fixtures are seed-deterministic by contract.
	d := Dataset{SchemaVersion: DatasetSchemaVersion, Name: "mira-synthetic", Version: datasetVersionV1}
	memories := []Memory{
		{ID: "m-apartment", SessionID: syntheticSession1, Wing: syntheticWingPersonal, Room: syntheticRoomHome, Content: "Nora moved to Cedar House, apartment 4B, on March 12."},
		{ID: "m-desk", SessionID: syntheticSession1, Wing: syntheticWingPersonal, Room: syntheticRoomHome, Content: "The desk for Nora's new apartment is 140 centimeters wide."},
		{ID: "m-coffee-old", SessionID: "session-2", Wing: syntheticWingPersonal, Room: syntheticRoomPrefs, Content: "Nora used to prefer dark roast coffee."},
		{ID: "m-coffee-new", SessionID: syntheticSession3, Wing: syntheticWingPersonal, Room: syntheticRoomPrefs, Content: "Nora now prefers light roast coffee, especially Ethiopian beans."},
		{ID: "m-trip-train", SessionID: "session-2", Wing: syntheticWingPersonal, Room: syntheticRoomTravel, Content: "Nora booked a train from Lyon to Turin for June 18."},
		{ID: "m-trip-hotel", SessionID: syntheticSession3, Wing: syntheticWingPersonal, Room: syntheticRoomTravel, Content: "The Turin hotel reservation is for two nights, June 18 through June 20."},
		{ID: "m-project-owner", SessionID: syntheticSession1, Wing: syntheticWingWork, Room: syntheticRoomProject, Content: "The Atlas migration is owned by Ravi."},
		{ID: "m-project-date", SessionID: syntheticSession3, Wing: syntheticWingWork, Room: syntheticRoomProject, Content: "The Atlas migration review is scheduled for September 9."},
	}
	for i := 0; i < 12; i++ {
		memories = append(memories, Memory{ID: "m-distractor-" + twoDigits(i), SessionID: "session-distractors", Wing: syntheticWingPersonal, Room: "notes", Content: distractors[rng.Intn(len(distractors))]})
	}
	d.Memories = memories
	d.Queries = []Query{
		{ID: "q-address", Text: "Where does Nora live now?", Wing: syntheticWingPersonal, Room: syntheticRoomHome, Budget: 256},
		{ID: "q-desk-paraphrase", Text: "How wide is the work table in the new flat?", Wing: syntheticWingPersonal, Room: syntheticRoomHome, Budget: 256},
		{ID: syntheticCoffeeQuery, Text: "Which coffee roast does Nora currently like?", Wing: syntheticWingPersonal, Room: syntheticRoomPrefs, Budget: 256},
		{ID: syntheticTurinQuery, Text: "When is Nora's trip to Turin and how long is the hotel stay?", Wing: syntheticWingPersonal, Room: syntheticRoomTravel, Budget: 384},
		{ID: "q-atlas-owner", Text: "Who is responsible for the Atlas project migration?", Wing: syntheticWingWork, Room: syntheticRoomProject, Budget: 256},
		{ID: "q-atlas-review", Text: "When will the Atlas migration be reviewed?", Wing: syntheticWingWork, Room: syntheticRoomProject, Budget: 256},
	}
	d.Judgments = []Judgment{
		{QueryID: "q-address", MemoryID: "m-apartment", Grade: 2},
		{QueryID: "q-desk-paraphrase", MemoryID: "m-desk", Grade: 2},
		{QueryID: syntheticCoffeeQuery, MemoryID: "m-coffee-new", Grade: 2}, {QueryID: syntheticCoffeeQuery, MemoryID: "m-coffee-old", Grade: 0},
		{QueryID: syntheticTurinQuery, MemoryID: "m-trip-train", Grade: 1}, {QueryID: syntheticTurinQuery, MemoryID: "m-trip-hotel", Grade: 2},
		{QueryID: "q-atlas-owner", MemoryID: "m-project-owner", Grade: 2},
		{QueryID: "q-atlas-review", MemoryID: "m-project-date", Grade: 2},
	}
	return d, ValidateDataset(d)
}

var distractors = []string{
	"The community garden on Cedar Street opens at eight in the morning.",
	"A blue notebook was left beside the meeting room window.",
	"The weekend market sells pears, bread, and fresh herbs.",
	"The library closes early on the first Wednesday of each month.",
	"A parcel for the design team arrived at the north entrance.",
	"The old bridge is closed while crews repaint its railings.",
}

func twoDigits(n int) string {
	if n < 10 {
		return "0" + string(rune('0'+n)) //nolint:gosec // G115: n is called only with bounded fixture indices 0–11.
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10)) //nolint:gosec // G115: n is called only with bounded fixture indices 0–11.
}
