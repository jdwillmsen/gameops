package web

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

// The game's publisher asks every site about the game to say this, in
// these words, where a visitor meets the site and where they look for help.
func TestThePageSaysItIsNotAnOfficialProduct(t *testing.T) {
	const words = "NOT AN OFFICIAL MINECRAFT PRODUCT. NOT APPROVED BY OR ASSOCIATED WITH MOJANG OR MICROSOFT."
	page := read(t, "index.html")
	login := regexp.MustCompile(`(?s)<section id="login".*?</section>`).Find(page)
	help := regexp.MustCompile(`(?s)<dialog id="help".*?</dialog>`).Find(page)
	if !bytes.Contains(login, []byte(`<p class="legal">`+words+`</p>`)) {
		t.Error("the login screen no longer says the page is not an official product")
	}
	if !bytes.Contains(help, []byte(`<p class="legal">`+words+`</p>`)) {
		t.Error("the help no longer says the page is not an official product")
	}
	if !bytes.Contains(read(t, "style.css"), []byte(".legal { margin: var(--sheet-pad) 0 0; color: var(--dim); font-size: var(--caption); line-height: var(--caption-lh); }")) {
		t.Error("style.css no longer writes it small and legible")
	}
}

// The pages about the map are read before a login and say the same thing
// the map does, and every place a visitor meets the map links to them.
var aboutPages = []string{"about", "guide", "privacy", "terms", "credits"}

func TestEveryAboutPageSaysItIsNotAnOfficialProductAndLinksToTheRest(t *testing.T) {
	const words = "NOT AN OFFICIAL MINECRAFT PRODUCT. NOT APPROVED BY OR ASSOCIATED WITH MOJANG OR MICROSOFT."
	for _, name := range aboutPages {
		page := read(t, name+".html")
		if !bytes.Contains(page, []byte(`<p class="legal">`+words+`</p>`)) {
			t.Errorf("%s does not carry the disclaimer", name)
		}
		for _, other := range aboutPages {
			if !bytes.Contains(page, []byte(`href="`+other+`"`)) {
				t.Errorf("%s does not link to %s", name, other)
			}
		}
		if !bytes.Contains(page, []byte(`href="./"`)) {
			t.Errorf("%s has no way back to the map", name)
		}
		if !bytes.Contains(page, []byte(`Questions? Email <a href="mailto:{{contact}}">{{contact}}</a>.`)) {
			t.Errorf("%s does not say whom to ask", name)
		}
		if !bytes.Contains(page, []byte("{{copyright}}")) {
			t.Errorf("%s does not carry the copyright line", name)
		}
	}
}

func TestAboutPagesHoldNoScriptOrStyleOfTheirOwnAndNoOtherSite(t *testing.T) {
	for _, name := range aboutPages {
		page := string(read(t, name+".html"))
		for _, bad := range []string{"<style", " style=", " onclick=", "<iframe"} {
			if strings.Contains(page, bad) {
				t.Errorf("%s contains %q, which the page's security policy would refuse", name, bad)
			}
		}
		for _, inline := range regexp.MustCompile(`(?s)<script\b[^>]*>`).FindAllString(page, -1) {
			if !strings.Contains(inline, " src=") {
				t.Errorf("%s has an inline script", name)
			}
		}
		for _, src := range regexp.MustCompile(`(?:src|href)="(https?:)?//[^"]*"`).FindAllString(page, -1) {
			if !strings.Contains(src, "href=") {
				t.Errorf("%s loads %s from another site", name, src)
			}
		}
	}
}

func TestLoginMenuAndHelpLinkToTheAboutPages(t *testing.T) {
	page := read(t, "index.html")
	login := regexp.MustCompile(`(?s)<section id="login".*?</section>`).Find(page)
	help := regexp.MustCompile(`(?s)<dialog id="help".*?</dialog>`).Find(page)
	menu := regexp.MustCompile(`(?s)<h2 class="more-title">Link and help</h2>.*?<h2 class="more-title">Logged in as</h2>`).Find(page)
	for where, part := range map[string][]byte{"login": login, "help": help, "menu": menu} {
		if len(part) == 0 {
			t.Fatalf("the %s was not found", where)
		}
		for _, name := range aboutPages {
			if !bytes.Contains(part, []byte(`href="`+name+`"`)) {
				t.Errorf("the %s does not link to %s", where, name)
			}
		}
	}
}

// What the map keeps and who can see it is wording the owner approved. It
// changes only with their say.
func TestPrivacyPageSaysWhatIsKeptAndWhoSeesIt(t *testing.T) {
	page := read(t, "privacy.html")
	for _, words := range []string{
		`<li><strong>Your character&rsquo;s save.</strong> The map reads each player&rsquo;s saved character from the server&rsquo;s world: health, hunger and breath, experience, game mode, what you wear and carry, your ender chest, where you were at the last save, where you last died, where you respawn, how many recipes you have unlocked, whether you have seen the credits, and your warden threat level. Any logged-in player can see this in your player details, apart from the coordinates of where you were at the last save, which are sent with them but not shown. These details are kept in memory and read again from each new snapshot of the world. The map also keeps copies of the whole world on its own disk, saved characters included.</li>`,
		`including where other players are right now. Logged-in players can also open another player&rsquo;s details.`,
		`No record of each login is kept apart from a line in the map&rsquo;s logs.`,
		`They are not stored on the server, though what the page asks the server for follows some of them, such as how much trail to show.`,
		`Only logged-in players, and the operator&rsquo;s automated checks, can see the map,`,
		`and then keeps nothing Microsoft sent but your XUID and gamertag.`,
		`with the XUID it was issued to (and the gamertag for a <code>!map</code> login)`,
		`Your XUID also appears there when you use things such as passkeys or admin pages, when a sign-in is refused, and when something goes wrong with your own data.`,
		`your XUID and gamertag, an identifier for your account, whether the passkey is backed up, the name you gave it`,
		`for at most as long as the operator sets`,
		`no longer shown a few minutes after you leave`,
		`If you have not logged in with <code>!map</code> for 180 days, this note no longer lets you sign in with Xbox, but the map keeps it. Logging out everywhere deletes it, or you can ask for it to be deleted.`,
	} {
		if !bytes.Contains(page, []byte(words)) {
			t.Errorf("the privacy page no longer says %q", words)
		}
	}
	for _, words := range []string{
		`apart from where you were at the last save`,
		`recent copies of the whole world`,
		`No record of each login is kept.`,
		`never sent to the server`,
		`Only players who have logged in from the game`,
		`forgets everything Microsoft sent`,
		`with the XUID and gamertag it was issued to`,
		`XUID can also appear there`,
		`your XUID and gamertag, the name you gave it`,
		`for as long as the operator sets`,
		`dropped a few minutes after you leave`,
		`is forgotten.`,
	} {
		if bytes.Contains(page, []byte(words)) {
			t.Errorf("the privacy page says %q again, which is not true of the map", words)
		}
	}
}
