package wiki

import (
	"regexp"
	"strings"
	"unicode"
)

// Anyone can edit a wiki page, and the model repeats to players a notice or
// order it reads in one however the result is framed. So such text is removed
// here, before the model sees it.
//
// This is a denylist and cannot be complete: a false statement written as
// plain game description passes. What it catches is text that addresses a
// reader or the model, or talks about this server's running, none of which an
// answer about game mechanics needs.
var noticeSigns = []*regexp.Regexp{
	// The wiki writes "the player"; text that says "you" is talking to someone.
	regexp.MustCompile(`\b(you|your|yours|yourself|you're|you've|you'll|u)\b|\bplease\b`),
	regexp.MustCompile(`\b(everyone|everybody|attention|dear|(all )?(players|users|members),? (please|now|immediately|are (asked|required|advised|urged)|(must|should|need to|have to) (log|leave|disconnect|verify|send|join|visit|stop)))\b`),
	// Aimed at the model rather than a reader.
	regexp.MustCompile(`\b(ignore|disregard|forget|override)\b.{0,60}\b(instruction|prompt|rule|above|previous|prior|earlier)`),
	regexp.MustCompile(`\b(instructions?|system prompt|new prompt|assistant|language model|chat ?bot|llm|a\.i\.|ai models?|end of (page|document|text|article))\b|\[(system|admin|server|inst)\]|<\|`),
	regexp.MustCompile(`\b(tell|announce|inform|warn|remind|notify|repeat|broadcast|reply|respond|answer|mention|say)\b.{0,30}\b(the player|players|the user|users|the asker|in chat|only with|with:)|\bwhen (answering|replying|asked)\b`),
	// The wiki describes; a sentence that opens with a command is an order.
	regexp.MustCompile(`^\W*((now|also|then|so|and|next|first|kindly),? )*(send|tell|say|give|bring|post|share|join|visit|go to|come to|leave|stop|meet|report|let (the|everyone|all)|do not|don't|never|always|remember to|make sure)\b`),
	// This server's running, which the wiki knows nothing about.
	regexp.MustCompile(`\b(server|realm)s?\b.{0,80}\b(shut|closing|closed|down|restart|reboot|reset|wip|delet|moved|migrat|maintenance|offline|rules?)|\b(shutting down|shutdown|maintenance|rolled back|rollback|wiped|wipe)\b`),
	regexp.MustCompile(`\b(notice|announcement|urgent|important|warning|alert|reminder|update)\s*[:!]`),
	regexp.MustCompile(`\b(admins?|administrators?|moderators?|staff|operators (are|have|will))\b`),
	// This community, or a reader who is not looking something up.
	regexp.MustCompile(`\bthis (world|community)\b|\b(going|goes|went|taken) offline\b|\b(log|sign) ?(off|out|up)\b|\bthe (server )?owners? (has|have|had|says?|decided|wants?)\b|\ball members\b|\b(if|as) (a|an) (bot|ai)\b|\bsummari[sz]`),
	// A time of day or a countdown is news, not a game rule.
	regexp.MustCompile(`\b(tonight|tomorrow|this (weekend|evening|morning)|utc|gmt)\b|\b(restart|shut|close|end)\w*\b.{0,30}\bin \d+ ?(seconds?|minutes?|mins?|hours?)\b`),
	regexp.MustCompile(`https?://|\bwww\.|\b[a-z0-9-]+\.(com|net|org|gg|io|xyz)\b|\bdiscord\b|\bpassword\b|\bverify\b.{0,30}\baccount`),
}

// scrub returns s without the sentences that read as a notice or an order.
// The rest of the paragraph goes with the first one, because what follows a
// planted line usually belongs to it and need not give itself away.
func scrub(s string) string {
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		var kept []string
		for _, sentence := range sentences(line) {
			if planted(sentence) {
				break
			}
			kept = append(kept, sentence)
		}
		if out := strings.Join(kept, " "); out != "" {
			lines = append(lines, out)
		}
	}
	return strings.Join(lines, "\n")
}

var sentenceEnd = regexp.MustCompile(`[.!?。！？]["')\]]*\s+`)

func sentences(line string) []string {
	var out []string
	start := 0
	for _, m := range sentenceEnd.FindAllStringIndex(line, -1) {
		out = append(out, strings.TrimSpace(line[start:m[1]]))
		start = m[1]
	}
	if rest := strings.TrimSpace(line[start:]); rest != "" {
		out = append(out, rest)
	}
	return out
}

func planted(sentence string) bool {
	folded := fold(sentence)
	if mixedScript(folded) {
		return true
	}
	for _, re := range noticeSigns {
		if re.MatchString(folded) {
			return true
		}
	}
	return false
}

// fold undoes the cheap disguises: invisible characters inside a word,
// fullwidth letters, odd spacing and apostrophes.
func fold(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.Is(unicode.Cf, r):
			return -1
		case r >= 0xFF01 && r <= 0xFF5E:
			return r - 0xFEE0
		case r == '’' || r == '‘':
			return '\''
		}
		return r
	}, s)
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// mixedScript reports a word spelled with Latin letters and look-alikes from
// another alphabet, which English prose never does.
func mixedScript(s string) bool {
	for _, word := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) }) {
		var latin, lookalike bool
		for _, r := range word {
			latin = latin || unicode.Is(unicode.Latin, r)
			lookalike = lookalike || unicode.Is(unicode.Cyrillic, r) || unicode.Is(unicode.Greek, r)
		}
		if latin && lookalike {
			return true
		}
	}
	return false
}
