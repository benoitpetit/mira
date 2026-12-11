package sharing

import "github.com/benoitpetit/mira/internal/config"

type Policy struct {
	Preferences bool
	Soul        bool
}

const SharedSoulIdentity = "mira-user"

func PolicyFromConfig(cfg *config.Config) Policy {
	if cfg == nil {
		return Policy{}
	}
	return Policy{Preferences: cfg.Sharing.Preferences, Soul: cfg.Sharing.Soul}
}
