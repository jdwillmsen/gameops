package arena

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// commandRate is the rate lab/arena.sh and lab/courses.sh assume the server
// drains console commands at. A reply that has come back shows its send has
// drained, so only the lines of an unconfirmed one are held against the rate.
const commandRate = 15

// batchLines is what one send puts in the server's queue: a command between
// two markers.
const batchLines = 3

// settle is how long between log reads while waiting for a command's line.
const settle = 50 * time.Millisecond

// replyWait bounds the wait for the server to get through what it was sent. It
// drains its console in order, so another writer's backlog is waited out too.
const replyWait = 10 * time.Second

// ErrNoReply means the server's answer was not logged within replyWait. It says
// nothing about what the answer is.
var ErrNoReply = errors.New("arena: no reply from the server console")

// Unanswered is ErrNoReply for a command the server still has queued, so Again
// can wait for its reply without sending it twice.
type Unanswered struct {
	Cmd   string
	Again func() (string, error)
}

func (u *Unanswered) Error() string {
	return fmt.Sprintf("%v to %q within %s", ErrNoReply, u.Cmd, replyWait)
}

func (u *Unanswered) Unwrap() error { return ErrNoReply }

// replyTries bounds the waits ExecPatiently gives one send.
const replyTries = 3

// ExecPatiently runs cmd and waits again for a reply that is late. The command
// is sent once, because some do their work again each time: a kit drops a
// second set of items.
func ExecPatiently(c Console, cmd string) (string, error) {
	out, err := c.Exec(cmd)
	var late *Unanswered
	for try := 1; try < replyTries && errors.As(err, &late); try++ {
		out, err = late.Again()
	}
	return out, err
}

// markerCommand removes a ticking area nobody added. That changes nothing, and
// the server's refusal repeats the name, which makes a line only this process
// can have caused.
const markerCommand = "tickingarea remove "

type shellConsole struct {
	sendArgs []string
	logsArgs []string

	run    func(name string, args []string) ([]byte, error)
	now    func() time.Time
	sleep  func(time.Duration)
	last   time.Time
	queued int // lines of the last send the server has not been seen to run
	marked int
}

// NewKubectlConsole drives the cluster lab's server pod. It uses the same
// commands as lab/arena.sh: kubectl exec pod -- send-command, and the pod's
// log for the result.
func NewKubectlConsole(namespace, pod string) Console {
	return newShell(
		[]string{"kubectl", "-n", namespace, "exec", pod, "--", "send-command"},
		[]string{"kubectl", "-n", namespace, "logs", pod},
	)
}

// NewDockerConsole drives a compose lab. It matches lab/arena.sh's compose
// invocation, including -T so exec does not claim a TTY.
func NewDockerConsole(composeFile, service string) Console {
	return newShell(
		[]string{"docker", "compose", "-f", composeFile, "exec", "-T", service, "send-command"},
		[]string{"docker", "compose", "-f", composeFile, "logs", "--no-log-prefix", service},
	)
}

func newShell(sendArgs, logsArgs []string) *shellConsole {
	return &shellConsole{
		sendArgs: sendArgs,
		logsArgs: logsArgs,
		run: func(name string, args []string) ([]byte, error) {
			return exec.Command(name, args...).CombinedOutput()
		},
		now:   time.Now,
		sleep: time.Sleep,
	}
}

// Send writes cmd without waiting for the server to say anything back.
func (c *shellConsole) Send(cmd string) error {
	c.pace()
	args := append(append([]string{}, c.sendArgs[1:]...), cmd)
	if _, err := c.run(c.sendArgs[0], args); err != nil {
		return fmt.Errorf("send %q: %w", cmd, err)
	}
	c.last, c.queued = c.now(), strings.Count(cmd, "\n")+1
	return nil
}

// pace holds back until the server has had time to run an unconfirmed send.
func (c *shellConsole) pace() {
	if wait := time.Duration(c.queued)*time.Second/commandRate - c.now().Sub(c.last); wait > 0 {
		c.sleep(wait)
	}
}

// Exec sends one command and returns what the server logged while running it.
//
// The console is shared and its replies carry no request id, so the command is
// written between two markers and only the lines between their echoes are
// returned. All three are sent at once, but send-command's echo writes them a
// line at a time, so another writer's command can still land between them, in
// a very small window. ParseCount refuses a second answer that disagrees; no
// other parser would notice one. Lines the server logs on its own can be in the
// reply too.
func (c *shellConsole) Exec(cmd string) (string, error) {
	c.pace()
	c.marked++
	name := fmt.Sprintf("crew-reply-%d-%d", c.now().UnixNano(), c.marked)
	opened, done := name+"-open", name+"-done"
	batch := markerCommand + opened + "\n" + cmd + "\n" + markerCommand + done
	args := append(append([]string{}, c.sendArgs[1:]...), batch)
	if out, err := c.run(c.sendArgs[0], args); err != nil {
		return string(out), fmt.Errorf("send %q: %w", cmd, err)
	}
	c.last, c.queued = c.now(), batchLines
	var await func() (string, error)
	await = func() (string, error) {
		deadline := c.now().Add(replyWait)
		for {
			c.sleep(settle)
			// The log is read whole and searched by name, so a restart that
			// shortens it cannot shift an older line into the reply.
			out, err := c.run(c.logsArgs[0], c.logsArgs[1:])
			if err != nil {
				return "", fmt.Errorf("read server log: %w", err)
			}
			if reply, ok := between(splitLog(string(out)), opened, done); ok {
				c.queued = 0
				return reply, nil
			}
			if !c.now().Before(deadline) {
				return "", &Unanswered{Cmd: cmd, Again: await}
			}
		}
	}
	return await()
}

// between returns the lines after the one naming opened and before the one
// naming done, and false while either is missing.
func between(lines []string, opened, done string) (string, bool) {
	end := -1
	for i := len(lines) - 1; i >= 0; i-- {
		switch {
		case end < 0:
			if strings.Contains(lines[i], done) {
				end = i
			}
		case strings.Contains(lines[i], opened):
			return strings.Join(lines[i+1:end], "\n"), true
		}
	}
	return "", false
}

func splitLog(text string) []string {
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}
