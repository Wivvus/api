package models

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxNameLength = 100

var (
	nameControlChars = regexp.MustCompile(`[\p{Cc}\p{Zl}\p{Zp}]`)

	// nameWebAddress matches "://", "www.", a domain followed by a path, and a domain with a well-known ending.
	// Endings that are also names, such as .dev, .li and .ng, are left out so that "R.Dev" is accepted.
	// Well-known endings need two characters before the dot, so that degrees such as "M.Com" are accepted.
	nameWebAddress = regexp.MustCompile(`(?i)://|www\.|[\p{L}\p{N}]\.\p{L}{2,}/|[\p{L}\p{N}]{2}\.(com|net|org|info|biz|xyz|online|site|shop|co\.[a-z]{2})([^\p{L}\p{M}\p{N}]|$)`)
)

// cleanName trims name and checks its length and characters. label describes the name in errors.
func cleanName(label, name string, maxLength int) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("%s is required", label)
	}
	if utf8.RuneCountInString(name) > maxLength {
		return "", fmt.Errorf("%s must be %d characters or fewer", label, maxLength)
	}
	if nameControlChars.MatchString(name) {
		return "", fmt.Errorf("%s can't contain line breaks or control characters", label)
	}
	return name, nil
}

// ValidateUserName checks a name someone has entered for themselves, and returns it trimmed.
// Don't use it on names from Google or existing accounts, which must never stop someone logging in.
func ValidateUserName(name string) (string, error) {
	name, err := cleanName("name", name, maxNameLength)
	if err != nil {
		return "", err
	}
	if !strings.ContainsFunc(name, isVisibleLetter) {
		return "", errors.New("name must contain at least one letter")
	}
	if strings.ContainsAny(name, "<>") {
		return "", errors.New("name can't contain < or >")
	}
	if nameWebAddress.MatchString(name) {
		return "", errors.New("name can't contain a web address")
	}
	return name, nil
}

// isVisibleLetter excludes the few characters, such as the Hangul filler, that Unicode classes as letters but are blank.
func isVisibleLetter(r rune) bool {
	return unicode.IsLetter(r) && !unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r)
}
