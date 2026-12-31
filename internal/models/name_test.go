package models

import (
	"strings"
	"testing"
	"time"
)

func TestValidateUserNameAccepts(t *testing.T) {
	tests := []struct{ name, want string }{
		{"Zoë", "Zoë"},
		{"Zoe\u0308", "Zoe\u0308"}, // combining diaeresis
		{"O'Brien", "O'Brien"},
		{"O’Brien", "O’Brien"},
		{"Anne-Marie", "Anne-Marie"},
		{"José María Pérez", "José María Pérez"},
		{"李小龙", "李小龙"},
		{"محمد", "محمد"},
		{"Владимир", "Владимир"},
		{"Nguyễn Văn A", "Nguyễn Văn A"},
		{"प्रिया", "प्रिया"},
		{"ක්\u200dරිස්ටෝපර්", "ක්\u200dරිස්ටෝපර්"}, // zero-width joiner
		{"علی\u200cرضا", "علی\u200cرضا"},           // zero-width non-joiner
		{"X Æ A-12", "X Æ A-12"},
		{"X", "X"},
		{"李", "李"},
		{"J.R.R. Tolkien", "J.R.R. Tolkien"},
		{"J.R.R.Tolkien", "J.R.R.Tolkien"},
		{"Martin Luther King Jr.", "Martin Luther King Jr."},
		{"St.John", "St.John"},
		{"R.Dev", "R.Dev"},
		{"A.Li", "A.Li"},
		{"Priya Sharma M.Com", "Priya Sharma M.Com"},
		{"Priya Sharma, B.Com.", "Priya Sharma, B.Com."},
		{"Priya Sharma B.Com (Hons)", "Priya Sharma B.Com (Hons)"},
		{"J.Comstock", "J.Comstock"},
		{"J.Comès", "J.Comès"},
		{"J.Come\u0300s", "J.Come\u0300s"},
		{"Kumar s/o Raman", "Kumar s/o Raman"},
		{"  Zoë \n", "Zoë"},
		{"\u00a0Zoë\u3000", "Zoë"},
		{strings.Repeat("é", 100), strings.Repeat("é", 100)},
		{" " + strings.Repeat("李", 100) + " ", strings.Repeat("李", 100)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ValidateUserName(tt.name)
			if err != nil || got != tt.want {
				t.Errorf("ValidateUserName(%q) = %q, %v, want %q", tt.name, got, err, tt.want)
			}
		})
	}
}

func TestValidateUserNameRejects(t *testing.T) {
	const (
		required = "name is required"
		tooLong  = "name must be 100 characters or fewer"
		control  = "name can't contain line breaks or control characters"
		letter   = "name must contain at least one letter"
		brackets = "name can't contain < or >"
		address  = "name can't contain a web address"
	)
	tests := []struct{ name, want string }{
		{"", required},
		{" \t\r\n\u00a0", required},
		{strings.Repeat("é", 101), tooLong},
		{"Zoë\nSmith", control},
		{"Zoë\r\nSmith", control},
		{"Zoë\tSmith", control},
		{"Zoë\x00Smith", control},
		{"Zoë\u0085Smith", control},
		{"Zoë\u2028Smith", control},
		{"Zoë\u2029Smith", control},
		{"12345", letter},
		{"-.'", letter},
		{"🏃", letter},
		{"\u200b\u200d", letter}, // zero-width space and joiner
		{"\u0301", letter},       // combining accent alone
		{"\u3164\uffa0", letter}, // Hangul fillers
		{"<b>Zoë</b>", brackets},
		{"Zoë >", brackets},
		{"https://example.test", address},
		{"HTTP://localhost", address},
		{"www.example.test", address},
		{"example.com", address},
		{"Visit Example.COM now", address},
		{"Zoë (example.org)", address},
		{"zoe@example.net", address},
		{"example.com.", address},
		{"example.co.uk", address},
		{"example.com.au", address},
		{"例え.com", address},
		{"example.ly/run", address},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := ValidateUserName(tt.name); err == nil || err.Error() != tt.want {
				t.Errorf("ValidateUserName(%q) = %q, %v, want error %q", tt.name, got, err, tt.want)
			}
		})
	}
}

func TestValidateEventName(t *testing.T) {
	const (
		required = "event name is required"
		tooLong  = "event name must be 100 characters or fewer"
		control  = "event name can't contain line breaks or control characters"
	)
	tests := []struct{ name, want, wantErr string }{
		{"Sunday 10k", "Sunday 10k", ""},
		{"  Sunday 10k\n", "Sunday 10k", ""},
		{"10", "10", ""},
		{"🏃‍♀️🌙", "🏃‍♀️🌙", ""},
		{"Run <3 @ https://example.com", "Run <3 @ https://example.com", ""},
		{strings.Repeat("é", 100), strings.Repeat("é", 100), ""},
		{"", "", required},
		{" \t\n", "", required},
		{strings.Repeat("é", 101), "", tooLong},
		{"Sunday\n10k", "", control},
		{"Sunday\x0010k", "", control},
	}
	for _, sport := range Sports {
		for _, tt := range tests {
			t.Run(sport+" "+tt.name, func(t *testing.T) {
				event := &Event{Sport: sport, Name: tt.name, Location: Location{Lat: 51.5, Long: -0.1}, StartTime: time.Now().Add(time.Hour)}
				err := ValidateEvent(event, SportDetails{Ride: &RideDetails{RideType: RideTypeRoad}, Padel: validPadel()}, SignUp{})
				if tt.wantErr != "" {
					if err == nil || err.Error() != tt.wantErr {
						t.Errorf("ValidateEvent error = %v, want %q", err, tt.wantErr)
					}
					return
				}
				if err != nil || event.Name != tt.want {
					t.Errorf("ValidateEvent left name %q, error %v, want name %q", event.Name, err, tt.want)
				}
			})
		}
	}
}
