package uiserver

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sync"

	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/redact"
)

// The changes the Settings routes make, shared by each route's handler and
// the save of an agent's proposal of the same change (proposers.go), so the
// two save alike: the same check of the input, the same change of the saved
// preferences and what follows a save.

// updatePreferences saves edit's change of the preferences when check (if
// set) accepts them as the writing transaction reads them; with no check it
// is Registry.UpdatePreferences. An error of check writes nothing.
func (a LocalAPI) updatePreferences(ctx context.Context, check func(repos.Preferences) error, edit func(repos.Preferences) repos.Preferences) (repos.Preferences, error) {
	if check == nil {
		return a.Registry.UpdatePreferences(ctx, edit)
	}
	return a.Registry.UpdatePreferencesIf(ctx, func(p repos.Preferences) (repos.Preferences, error) {
		if err := check(p); err != nil {
			return p, err
		}
		return edit(p), nil
	})
}

// checkTimeLimits refuses what PUT /api/settings/time-limits refuses (400).
// A session time limit, when given, may also be zero: no limit.
func checkTimeLimits(review, run int, session *int) error {
	if review < 1 || run < 1 || repos.ValidateTimeLimit(review) != nil || repos.ValidateTimeLimit(run) != nil {
		return fmt.Errorf("time limits must be between 1 and %d minutes", repos.MaxTimeLimit)
	}
	if session != nil && repos.ValidateTimeLimit(*session) != nil {
		return fmt.Errorf("the session time limit must be 0 (no limit) or between 1 and %d minutes", repos.MaxTimeLimit)
	}
	return nil
}

// setTimeLimits is PUT /api/settings/time-limits' change. A session time
// limit left out keeps the saved one.
func setTimeLimits(p repos.Preferences, review, run int, session *int) repos.Preferences {
	p.ReviewTimeLimit, p.RunTimeLimit = review, run
	if session != nil {
		p.SessionTimeLimit = new(int)
		*p.SessionTimeLimit = *session
	}
	return p
}

// setAgentEnv is PUT /api/settings/agent-env's change, of an environment
// config.ValidateAgentEnv accepted: the app's environment replaces the
// config file's, and an empty one goes back to the file's.
func setAgentEnv(p repos.Preferences, env map[string]string) repos.Preferences {
	if len(env) == 0 {
		env = nil
	}
	p.AgentEnv = env
	// A hidden value removed or replaced is no longer kept hidden.
	p.AgentEnvHidden = slices.DeleteFunc(slices.Clone(p.AgentEnvHidden), func(name string) bool {
		_, set := env[name]
		return !set
	})
	if len(p.AgentEnvHidden) == 0 {
		p.AgentEnvHidden = nil
	}
	return p
}

// checkJobConcurrency refuses what PUT /api/settings/job-concurrency
// refuses (400).
func checkJobConcurrency(n int) error {
	if n < 1 || n > repos.MaxJobConcurrency {
		return fmt.Errorf("job_concurrency must be between 1 and %d", repos.MaxJobConcurrency)
	}
	return nil
}

// concurrencyMu makes each change of the job concurrency, its save and its
// application to the running queue, one step, so the queue ends with the
// saved value.
var concurrencyMu sync.Mutex

// saveJobConcurrency is PUT /api/settings/job-concurrency's save of a checked
// n, when check (if set) accepts the saved preferences, and applies the
// saved value to the running queue.
func (a LocalAPI) saveJobConcurrency(ctx context.Context, n int, check func(repos.Preferences) error) (repos.Preferences, error) {
	concurrencyMu.Lock()
	defer concurrencyMu.Unlock()
	prefs, err := a.updatePreferences(ctx, check, func(p repos.Preferences) repos.Preferences {
		p.JobConcurrency = n
		return p
	})
	if err != nil {
		return repos.Preferences{}, err
	}
	if a.ConcurrencyChanged != nil {
		a.ConcurrencyChanged(prefs.Concurrency())
	}
	return prefs, nil
}

// secretEnvName matches a variable name that holds a secret by convention:
// it says secret or password anywhere, has a key, token, credential, PAT or
// cookie word, or ends in auth or pass. MAX_THINKING_TOKENS,
// KEYBOARD_LAYOUT, SSH_AUTH_SOCK and GOPRIVATE stay shown, and so does a
// name of a path (pathEnvName).
var secretEnvName = regexp.MustCompile(`(?i)SECRET|PASSWORD|PASSWD|(^|_)(TOKEN|API_?KEY|KEY|CREDENTIALS?|PAT|COOKIES?)(_|$)|(^|_)(AUTH|PASS)$`)

// pathEnvName matches a variable name of a path, such as PRIVATE_KEY_PATH:
// its value is where a secret is, not the secret.
var pathEnvName = regexp.MustCompile(`(?i)_(PATH|FILE|DIR)$`)

// maskAgentEnv is the agent environment as the Settings routes answer it:
// a variable that looks secret (its name, or a secret the redactor finds in
// its value) has its value left out, and masked says it is set, by its last
// four characters when it is long enough to keep them hidden. Every other
// value, such as a path, is shown, so it can be edited.
// hidden names variables kept hidden whatever their name or value
// (repos.Preferences.AgentEnvHidden).
func maskAgentEnv(ctx context.Context, env map[string]string, hidden []string) (shown, masked map[string]string) {
	shown, masked = map[string]string{}, map[string]string{}
	engine, _ := redact.Shared()
	for name, value := range env {
		kept := value != "" && slices.Contains(hidden, name)
		if !kept && !secretEnvValue(ctx, engine, name, value) {
			shown[name] = value
			continue
		}
		shown[name] = ""
		masked[name] = "set"
		if runes := []rune(value); len(runes) >= 16 {
			masked[name] = "ends in " + string(runes[len(runes)-4:])
		}
	}
	return shown, masked
}

// secretEnvValue says whether a variable's value is kept from the Settings
// routes' answers. A redactor that cannot be built masks every value.
func secretEnvValue(ctx context.Context, engine *redact.Engine, name, value string) bool {
	if value == "" {
		return false
	}
	if secretEnvName.MatchString(name) && !pathEnvName.MatchString(name) || engine == nil {
		return true
	}
	spans, err := engine.FindContext(ctx, name+"="+value)
	if err != nil {
		return true
	}
	for _, span := range spans {
		if !span.Email {
			return true
		}
	}
	return false
}

// keepAgentEnv is PUT /api/settings/agent-env's environment: env with each
// variable of keep set to its value in current, the environment in force,
// and each variable of renamed set to the value in current of the name it
// had, so a value the Settings routes never showed is kept, also under a
// new name, without the app sending it back. hidden are the names whose
// values it kept, which stay hidden.
func keepAgentEnv(env map[string]string, keep []string, renamed map[string]string, current map[string]string) (next map[string]string, hidden []string, err error) {
	next = maps.Clone(env)
	if next == nil {
		next = map[string]string{}
	}
	from := maps.Clone(renamed)
	if from == nil {
		from = map[string]string{}
	}
	for _, name := range keep {
		if _, both := from[name]; both {
			return nil, nil, fmt.Errorf("%s is both kept and the new name of a renamed variable", name)
		}
		from[name] = name
	}
	for name, old := range from {
		value, ok := current[old]
		if !ok {
			return nil, nil, fmt.Errorf("%s is not set, so its value cannot be kept", old)
		}
		if _, given := next[name]; given {
			return nil, nil, fmt.Errorf("%s is both given and kept", name)
		}
		next[name] = value
		hidden = append(hidden, name)
	}
	slices.Sort(hidden)
	return next, hidden, config.ValidateAgentEnv(next)
}
