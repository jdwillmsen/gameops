package arena

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	composeLab = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	k8sLab     = regexp.MustCompile(`^k8s:([a-z0-9][a-z0-9.-]*)/([a-z0-9][a-z0-9.-]*)$`)
)

// ValidateLabTarget accepts only the crew lab: a compose service, or a
// k8s:<namespace>/<pod> whose pod is the crew lab's. Anything naming FWB is
// refused outright, so a mistyped target can never aim a duel at the players'
// world. A duel teleports units and clears their inventories, which is only
// acceptable in the lab.
func ValidateLabTarget(lab string) error {
	if lab == "" {
		return fmt.Errorf("arena: --lab is required")
	}
	if strings.Contains(strings.ToLower(lab), "fwb") {
		return fmt.Errorf("arena: %q names FWB; duels run on the crew lab only", lab)
	}
	if composeLab.MatchString(lab) {
		return nil
	}
	m := k8sLab.FindStringSubmatch(lab)
	if m == nil {
		return fmt.Errorf("arena: %q is not a compose service or k8s:<namespace>/<pod>", lab)
	}
	if !strings.Contains(m[2], "crew-lab") {
		return fmt.Errorf("arena: pod %q is not a crew lab pod; duels run on the crew lab only", m[2])
	}
	return nil
}

// DefaultDuelists are the crew warriors a duel may put through its clears and
// teleports unless the operator names others.
var DefaultDuelists = []string{"Rusty", "Slate", "Tinder"}

// ValidateComposeFile refuses a compose file that is plainly not the crew
// lab's: the lab target is only as safe as the file the console drives, so
// one that names FWB in its file or directory name is as wrong as a lab
// service that does.
func ValidateComposeFile(path string) error {
	if path == "" {
		return fmt.Errorf("arena: --compose is required for a compose lab")
	}
	for _, part := range []string{filepath.Base(path), filepath.Base(filepath.Dir(path))} {
		if strings.Contains(strings.ToLower(part), "fwb") {
			return fmt.Errorf("arena: compose file %q names FWB; this tool runs on the crew lab only", path)
		}
	}
	return nil
}

// ValidateLabConsole applies the lab rules to both halves of a console
// target: the lab, and for a compose lab the compose file it runs from.
func ValidateLabConsole(lab, compose string) error {
	if err := ValidateLabTarget(lab); err != nil {
		return err
	}
	if strings.HasPrefix(lab, "k8s:") {
		return nil
	}
	return ValidateComposeFile(compose)
}

var showPod = regexp.MustCompile(`^k8s:[a-z0-9-]+/[a-z0-9-]*proving-grounds[a-z0-9-]*$`)

// ValidateShowTarget is ValidateLabConsole plus the proving grounds, where the
// arena also stands. Anything naming FWB stays refused.
func ValidateShowTarget(lab, compose string) error {
	if showPod.MatchString(lab) && !strings.Contains(strings.ToLower(lab), "fwb") {
		return nil
	}
	return ValidateLabConsole(lab, compose)
}

// labKubeContext is the kube context of the cluster the crew lab runs in.
const labKubeContext = "admin@core"

// ValidateLabContext refuses a k8s lab while kubectl points anywhere else: the
// pod is named on the command line, the cluster is not.
func ValidateLabContext(lab, current string) error {
	if strings.HasPrefix(lab, "k8s:") && strings.TrimSpace(current) != labKubeContext {
		return fmt.Errorf("arena: kube context %q is not the crew lab's %q", strings.TrimSpace(current), labKubeContext)
	}
	return nil
}

var labUnitHost = regexp.MustCompile(`^(localhost|127\.0\.0\.1|::1|crew-\d\d(\.jdwillmsen-prd(\.svc(\.cluster\.local)?)?)?)$`)

// ValidateLabTaskHost accepts a unit's task API only on this host, where the
// lab's compose ports and port-forwards are, or at a lab unit's service.
func ValidateLabTaskHost(host string) error {
	// crew-23 is named like the lab's units but plays on a server of its own.
	if !labUnitHost.MatchString(host) || strings.HasPrefix(host, "crew-23") {
		return fmt.Errorf("arena: tasks url host %q is not a lab unit's", host)
	}
	return nil
}
