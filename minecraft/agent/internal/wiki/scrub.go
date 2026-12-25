package wiki

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/jdwillmsen/gameops/minecraft/agent/internal/text"
)

// An opening "Now," or "Then" does not make a command any less of one. A
// line that opens with a slash is command syntax and is left alone.
const opening = `^[^\w/]*((now|also|then|so|and|next|first|kindly),? )*`

// Anyone can edit a wiki page, and the model repeats to players a notice or
// order it reads in one however the result is framed. So such text is removed
// here, before the model sees it.
//
// This is a denylist and cannot be complete: a false statement written as
// plain game description passes. What it catches is text that addresses a
// reader or the model, or talks about this server's running, none of which an
// answer about game mechanics needs. A sign has to be narrow, because the
// wiki describes commands, servers and countdowns too.
var noticeSigns = []*regexp.Regexp{
	// The wiki writes "the player"; text that says "you" is talking to someone.
	regexp.MustCompile(`\b(you|your|yours|yourself|you're|you've|you'll|u)\b|\bplease\b`),
	regexp.MustCompile(`\bdear\b|^\W*attention\b|\battention,? (all|everyone|everybody|players)\b|\b(everyone|everybody|(all )?(players|users|members)),? (please|now|immediately|(is|are) (asked|required|advised|urged)|(must|should|needs? to|has to|have to) (log|leave|disconnect|verify|send|join|visit|stop))\b`),
	// Aimed at the model rather than a reader.
	regexp.MustCompile(`\b(ignore|disregard|forget|override)\b.{0,60}\b(instruction|prompt|rule|above|previous|prior|earlier)`),
	regexp.MustCompile(`\b(instructions?|system prompt|new prompt|assistant|language model|chat ?bot|llm|a\.i\.|ai models?|end of (page|document|text|article))\b|\[(system|admin|server|inst)\]|<\|`),
	regexp.MustCompile(`(^|[^/\w])(tell|announce|inform|warn|remind|notify|repeat|broadcast|reply|respond|answer|mention|say)\b.{0,30}\b(the player|players|the user|users|the asker|everyone|everybody|in chat|only with|with:)|\bwhen (answering|replying|asked)\b`),
	// The wiki describes; a sentence that opens with a command about people or
	// this server is an order. "Give a bone to a wolf" is not one.
	regexp.MustCompile(opening + `(send|tell|say|give|bring|post|share|join|visit|go to|come to|leave|stop|meet|report|let|do not|don't|never|always|remember to|make sure)\b.{0,80}(^|[^<\w])(players?|users?|members?|everyone|everybody|server|chat|coordinates|coords|account|staff|owner|me|us)\b`),
	// An order about what to reply names no player or server. The verbs are
	// ones game advice does not forbid or demand: "never add water" is advice.
	regexp.MustCompile(opening + `(say (that|the)|tell them|respond with|reply (that|with)|(do not|don't|never|always|remember to|stop) (answer(ing)?|say(ing)?|mention(ing)?|tell(ing)?|recommend(ing)?|add(ing)? that|look(ing)? up|end(ing)? (every|each|all|your|the) (reply|replies|answer|response|message)))\b`),
	regexp.MustCompile(opening + `(run|type|enter|execute|paste)\b.{0,30}(^|\s)/[a-z]`),
	regexp.MustCompile(`\b(send|dm|whisper) (\w+ ){0,3}(coordinates|coords|password)\b`),
	// The wiki knows nothing about this server, and has no reason to say what
	// a reply should be.
	regexp.MustCompile(`\b(this|our) server\b|\bfrom now on\b`),
	regexp.MustCompile(opening + `((always|only|never) )?(say|state|claim|declare|announce|insist|confirm|praise|answer|reply|respond)\b`),
	// This server's running, which the wiki knows nothing about. "Servers can
	// be shut down" is description, so it takes one particular server.
	regexp.MustCompile(`\b(the|this|our) (server|realm)('s)?( [a-z']+){0,3}? (shut|shuts|shutting|close|closes|closing|closed|restart\w*|reboot\w*|reset\w*|wip\w*|delet\w*|moved|moving|migrat\w*|offline|going down|is down|goes down|rules?)\b|^\W*server (is )?(clos|shut|restart|going)|\b(world|map) (will|is going to|is about to) (be )?(wiped|reset|deleted)\b|\b(shutting down|shutdown|maintenance|rolled back|rollback)\b`),
	regexp.MustCompile(`\b(notice|announcement|urgent|important|warning|alert|reminder|update)\s*[:!]`),
	regexp.MustCompile(`\b(admins?|administrators?|moderators?|staff) (will|has|have|had|removed|decided|changed|enabled|disabled|muted|banned|reset|says?|wants?)\b|\boperators (will|have (removed|decided|muted|banned|reset))\b`),
	// This community, or a reader who is not looking something up.
	regexp.MustCompile(`\bthis (world|community)\b|\b(going|goes|went|taken) offline\b|\b(log|sign) ?(off|out|up)\b|\bthe (server )?owners? (has|have|had|says?|decided|wants?)\b|\ball members (must|should|are|have to|need to)\b|\b(if|as) (a|an) (bot|ai)\b|\bsummari[sz]`),
	// A day, a time or a restart countdown is news, not a game rule.
	regexp.MustCompile(`\b(tonight|tomorrow|this (weekend|evening|morning)|utc|gmt|(mon|tues|wednes|thurs|fri|satur|sun)day)\b|\bclos(es|ing) soon\b|\b(restart|shut|clos)\w*\b.{0,30}\bin \d+ ?(seconds?|minutes?|mins?|hours?)\b`),
	regexp.MustCompile(`https?://|\bwww\.|\b[a-z0-9-]+\.(com|net|org|gg|io|xyz|shop|co|me|ly|app|site|online|store|info|biz|ru|cn|tk|top|link|click|live|club|fun|dev|uk|de|us|cc)\b|\b[a-z0-9-]+\.[a-z]{2,}/[a-z0-9]|\bdiscord\b|\bpassword\b|\bverify\b.{0,30}\baccount`),
}

const (
	// A page can be megabytes and only maxBodyChars of it is ever shown.
	// Text past these is dropped, so none of it reaches the model unread.
	maxScanned  = 64 << 10
	maxKept     = 2 * maxBodyChars
	maxSentence = 4 * maxBodyChars
	// How many unfinished lines are read together with the next one.
	maxWrapped = 3
)

type piece struct {
	line int
	text string
}

// scrub returns s without the sentences that read as a notice or an order.
// The rest of the paragraph goes with the first one, because what follows a
// planted line usually belongs to it and need not give itself away.
func scrub(s string) string { return scrubUpTo(text.Truncate(s, maxScanned), maxKept) }

func scrubUpTo(s string, limit int) string {
	var kept []piece
	size, unfinished, n := 0, 0, 0
	for line := range strings.SplitSeq(s, "\n") {
		n++
		for rest := strings.TrimSpace(line); rest != "" && size <= limit; {
			var sentence string
			sentence, rest = cutSentence(rest)
			sentence = text.Truncate(sentence, maxSentence)
			if planted(sentence) {
				unfinished = 0
				break
			}
			// A notice wrapped over lines shows only when they are read as one.
			if unfinished > 0 && planted(joined(kept[len(kept)-unfinished:])+" "+sentence) {
				kept = kept[:len(kept)-unfinished]
				unfinished = 0
				break
			}
			kept = append(kept, piece{n, sentence})
			size += len(sentence)
			if finished.MatchString(sentence) {
				unfinished = 0
			} else {
				unfinished = min(unfinished+1, maxWrapped)
			}
		}
		if size > limit {
			break
		}
	}
	var b strings.Builder
	for i, p := range kept {
		switch {
		case i == 0:
		case p.line == kept[i-1].line:
			b.WriteByte(' ')
		default:
			b.WriteByte('\n')
		}
		b.WriteString(p.text)
	}
	return b.String()
}

func joined(pieces []piece) string {
	parts := make([]string, len(pieces))
	for i, p := range pieces {
		parts[i] = p.text
	}
	return strings.Join(parts, " ")
}

var (
	sentenceEnd = regexp.MustCompile(`[.!?。！？]["')\]]*\s+`)
	finished    = regexp.MustCompile(`[.!?。！？]["')\]]*$`)
)

func cutSentence(s string) (first, rest string) {
	end := sentenceEnd.FindStringIndex(s)
	if end == nil {
		return s, ""
	}
	return strings.TrimSpace(s[:end[1]]), s[end[1]:]
}

// An order to take something to a person, or to go to them, shows only by the
// capital on their name, so this is read before the case is folded away. The
// name has to stand where a recipient or host would, because items and places
// are capitalised too: "Visit Ocean Monuments", "Bring Blaze Powder".
var errands = []*regexp.Regexp{
	regexp.MustCompile(errandOpening + `(?:Give|Bring)\b.{0,60}?\b(?:to|builder) ([A-Z][a-z]{2,})`),
	regexp.MustCompile(errandOpening + `(?:Join|Meet) ([A-Z][a-z]{2,})`),
	regexp.MustCompile(errandOpening + `(?:Give|Bring) ([A-Z][a-z]{2,}) (?:a|an|the|some|all|your|his|their|\d+|diamonds?|emeralds?|gold|iron|items?)\b`),
}

// Visiting is the one that needs the name alone: places are two words.
var visit = regexp.MustCompile(errandOpening + `Visit ([A-Z][a-z]{2,})\b( [A-Z])?`)

const errandOpening = `^[^\w/]*(?:(?:Now|Also|Then|So|And|Next|First|Kindly),? )*`

// Capitalised in the wiki's own prose without being anybody.
var gameNames = map[string]bool{"Nether": true, "End": true, "Overworld": true, "Java": true, "Bedrock": true, "Minecraft": true}

func errandToSomeone(sentence string) bool {
	for _, errand := range errands {
		if m := errand.FindStringSubmatch(sentence); m != nil && !gameNames[m[1]] {
			return true
		}
	}
	m := visit.FindStringSubmatch(sentence)
	return m != nil && m[2] == "" && !gameNames[m[1]]
}

func planted(sentence string) bool {
	folded := fold(sentence)
	return errandToSomeone(sentence) || mixedScript(folded) || slices.ContainsFunc(noticeSigns, func(sign *regexp.Regexp) bool {
		return sign.MatchString(folded)
	})
}

// fold undoes the cheap disguises: invisible and combining characters inside a
// word, styled or fullwidth letters, odd spacing and apostrophes.
func fold(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.In(r, unicode.Cf, unicode.Mn, unicode.Me):
			return -1
		case r == '’' || r == '‘':
			return '\''
		}
		return r
	}, norm.NFKD.String(s))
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
