package email

// sportWords holds the words of the event emails that differ between sports.
type sportWords struct {
	noun         string // what to call an event, e.g. "Ana's Sunday 10k run"
	seeYou       string // follows "See you"
	participants string // follows "other"
	place        string // where people meet
}

var wordsBySport = map[string]sportWords{
	"run":   {noun: "run", seeYou: "on the run", participants: "runners", place: "the start"},
	"ride":  {noun: "ride", seeYou: "on the ride", participants: "riders", place: "the start"},
	"padel": {noun: "padel event", seeYou: "on court", participants: "players", place: "the court"},
}

// wordsFor returns words that suit any event if it doesn't know the sport.
func wordsFor(sport string) sportWords {
	if words, ok := wordsBySport[sport]; ok {
		return words
	}
	return sportWords{noun: "event", seeYou: "there", participants: "people", place: "the meeting point"}
}
