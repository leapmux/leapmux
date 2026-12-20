//go:build !setup_e2e

package service

func (svc *Service) initialAgentLauncher() agentLauncher {
	return svc.Agents.StartAgent
}
