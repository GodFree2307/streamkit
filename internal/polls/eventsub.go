package polls

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/kawaii-shakal/open-stream-dashboard/internal/twitch"
)

type AuthProvider interface {
	Session() twitch.Session
	AccessToken(ctx context.Context) (string, error)
	RefreshToken(ctx context.Context) (string, error)
	OnChange(fn func(twitch.Session)) func()
}

var pollScopes = []string{
	twitch.ScopeReadPolls,
	twitch.ScopeReadPredictions,
}

func buildSubscriptions(sess twitch.Session) ([]twitch.SubscriptionSpec, []string, []string, []string) {
	if !sess.Active || sess.UserID == "" {
		return nil, []string{}, []string{}, slices.Clone(pollScopes)
	}
	var (
		subs    []twitch.SubscriptionSpec
		granted = make([]string, 0, len(pollScopes))
		missing = make([]string, 0, len(pollScopes))
	)
	cond := func() map[string]string {
		return map[string]string{"broadcaster_user_id": sess.UserID}
	}
	if sess.HasScope(twitch.ScopeReadPolls) {
		granted = append(granted, twitch.ScopeReadPolls)
		for _, typ := range []string{"channel.poll.begin", "channel.poll.progress", "channel.poll.end"} {
			subs = append(subs, twitch.SubscriptionSpec{Type: typ, Version: "1", Condition: cond()})
		}
	} else {
		missing = append(missing, twitch.ScopeReadPolls)
	}
	if sess.HasScope(twitch.ScopeReadPredictions) {
		granted = append(granted, twitch.ScopeReadPredictions)
		for _, typ := range []string{"channel.prediction.begin", "channel.prediction.progress", "channel.prediction.lock", "channel.prediction.end"} {
			subs = append(subs, twitch.SubscriptionSpec{Type: typ, Version: "1", Condition: cond()})
		}
	} else {
		missing = append(missing, twitch.ScopeReadPredictions)
	}
	topics := make([]string, 0, len(subs))
	for _, spec := range subs {
		topics = append(topics, spec.Type)
	}
	return subs, topics, granted, missing
}

func (s *Service) reconcileTwitch() {
	if s.auth == nil || s.ctx.Err() != nil {
		s.stopTwitch()
		return
	}
	sess := s.auth.Session()
	subs, topics, granted, missing := buildSubscriptions(sess)
	if !sess.Active || sess.UserID == "" || len(subs) == 0 {
		s.mu.Lock()
		s.twitchStatus = TwitchStatus{
			State:         StateDisconnected,
			Login:         sess.Login,
			ActiveTopics:  []string{},
			GrantedScopes: granted,
			MissingScopes: missing,
		}
		s.mu.Unlock()
		s.stopTwitch()
		s.publishState()
		return
	}

	sortedScopes := slices.Clone(granted)
	sort.Strings(sortedScopes)
	key := sess.ClientID + ":" + sess.UserID + ":" + strings.Join(sortedScopes, ",")

	s.mu.Lock()
	if s.twitchKey == key && s.twitchCancel != nil {
		s.twitchStatus.Login = sess.Login
		s.twitchStatus.ActiveTopics = topics
		s.twitchStatus.GrantedScopes = granted
		s.twitchStatus.MissingScopes = missing
		s.mu.Unlock()
		s.publishState()
		return
	}
	oldCancel := s.twitchCancel
	oldDone := s.twitchDone
	s.twitchGen++
	gen := s.twitchGen
	s.twitchKey = key
	runCtx, cancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	s.twitchCancel = cancel
	s.twitchDone = done
	s.twitchStatus = TwitchStatus{
		Connected:     false,
		State:         StateConnecting,
		Login:         sess.Login,
		ActiveTopics:  topics,
		GrantedScopes: granted,
		MissingScopes: missing,
	}
	s.mu.Unlock()

	if oldCancel != nil {
		oldCancel()
	}
	if oldDone != nil {
		<-oldDone
	}
	s.publishState()

	go func() {
		defer close(done)
		twitch.RunEventSub(runCtx, twitch.EventSubConfig{
			WSURL:            s.opts.WSURL,
			SubscriptionsURL: s.opts.SubscriptionsURL,
			ClientID:         sess.ClientID,
			HTTPClient:       s.opts.HTTPClient,
			Subscriptions:    subs,
			Token: func(ctx context.Context, forceRefresh bool) (string, error) {
				if forceRefresh {
					return s.auth.RefreshToken(ctx)
				}
				return s.auth.AccessToken(ctx)
			},
			OnNotification: func(n twitch.Notification) {
				s.ApplyNotification(n)
			},
			OnStatus: func(cs twitch.ConnectionStatus) {
				s.mu.Lock()
				if s.twitchGen != gen {
					s.mu.Unlock()
					return
				}
				st := string(cs.State)
				if cs.State == twitch.StateReconnecting {
					st = StateConnecting
				}
				s.twitchStatus.State = st
				s.twitchStatus.Connected = cs.State == twitch.StateConnected
				s.twitchStatus.LastError = sanitizeLastError(cs.LastError)
				s.mu.Unlock()
				s.publishState()
			},
		})
	}()
}

func (s *Service) stopTwitch() {
	s.mu.Lock()
	cancel := s.twitchCancel
	done := s.twitchDone
	s.twitchKey = ""
	s.twitchGen++
	s.twitchCancel = nil
	s.twitchDone = nil
	s.twitchStatus.Connected = false
	s.twitchStatus.State = StateDisconnected
	s.twitchStatus.LastError = ""
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func sanitizeLastError(raw string) string {
	s := strings.TrimSpace(raw)
	if hasControlChar(s) {
		s = strings.Map(func(r rune) rune {
			if r < 32 || r == 127 {
				return ' '
			}
			return r
		}, s)
	}
	return clampRunes(s, 160)
}

func predictionColor(raw string, idx int) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "blue":
		return "#38bdf8"
	case "pink":
		return "#f472b6"
	}
	palette := []string{"#38bdf8", "#f472b6", "#a78bfa", "#34d399", "#fbbf24", "#fb7185", "#60a5fa", "#2dd4bf", "#f97316", "#c084fc"}
	return palette[idx%len(palette)]
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

type pollChoicePayload struct {
	ID                 string `json:"id"`
	Title              string `json:"title"`
	Votes              int    `json:"votes"`
	ChannelPointsVotes int    `json:"channel_points_votes"`
	BitsVotes          int    `json:"bits_votes"`
}

type pollEventPayload struct {
	ID        string              `json:"id"`
	Title     string              `json:"title"`
	Choices   []pollChoicePayload `json:"choices"`
	Status    string              `json:"status"`
	StartedAt string              `json:"started_at"`
	EndsAt    string              `json:"ends_at"`
	EndedAt   string              `json:"ended_at"`
}

type predictorPayload struct {
	UserID            string `json:"user_id"`
	UserLogin         string `json:"user_login"`
	UserName          string `json:"user_name"`
	ChannelPointsUsed int    `json:"channel_points_used"`
}

type predictionOutcomePayload struct {
	ID            string             `json:"id"`
	Title         string             `json:"title"`
	Color         string             `json:"color"`
	Users         int                `json:"users"`
	ChannelPoints int                `json:"channel_points"`
	TopPredictors []predictorPayload `json:"top_predictors"`
}

type predictionEventPayload struct {
	ID               string                     `json:"id"`
	Title            string                     `json:"title"`
	WinningOutcomeID string                     `json:"winning_outcome_id"`
	Outcomes         []predictionOutcomePayload `json:"outcomes"`
	Status           string                     `json:"status"`
	StartedAt        string                     `json:"started_at"`
	LocksAt          string                     `json:"locks_at"`
	LockedAt         string                     `json:"locked_at"`
	EndedAt          string                     `json:"ended_at"`
}

func ParseEventSubNotification(n twitch.Notification, now time.Time) (*ActiveItem, bool) {
	ts := now.UTC().Format(time.RFC3339)
	switch n.SubscriptionType {
	case "channel.poll.begin", "channel.poll.progress", "channel.poll.end":
		var p pollEventPayload
		if err := json.Unmarshal(n.Event, &p); err != nil || strings.TrimSpace(p.Title) == "" {
			return nil, false
		}
		item := &ActiveItem{
			ID:        strings.TrimSpace(p.ID),
			Kind:      KindPoll,
			Title:     clampRunes(p.Title, maxTitleRunes),
			Status:    PhaseActive,
			Options:   make([]Option, 0, len(p.Choices)),
			WinnerIDs: []string{},
			StartedAt: strings.TrimSpace(p.StartedAt),
			EndsAt:    strings.TrimSpace(p.EndsAt),
			EndedAt:   strings.TrimSpace(p.EndedAt),
			UpdatedAt: ts,
		}
		totalVotes := 0
		for i, c := range p.Choices {
			if i >= maxChoices {
				break
			}
			votes := c.Votes
			cpBits := c.ChannelPointsVotes + c.BitsVotes
			if cpBits > votes {
				votes = cpBits
			}
			if votes < 0 {
				votes = 0
			}
			totalVotes += votes
			id := strings.TrimSpace(c.ID)
			if id == "" {
				id = string(rune('a' + i))
			}
			item.Options = append(item.Options, Option{
				ID:            id,
				Title:         clampRunes(c.Title, maxChoiceRunes),
				Votes:         votes,
				ChannelPoints: max(0, c.ChannelPointsVotes),
			})
		}
		item.TotalVotes = totalVotes
		maxVotes := 0
		for i := range item.Options {
			if totalVotes > 0 {
				item.Options[i].Percent = round1(float64(item.Options[i].Votes) * 100 / float64(totalVotes))
			}
			if item.Options[i].Votes > maxVotes {
				maxVotes = item.Options[i].Votes
			}
		}
		if n.SubscriptionType == "channel.poll.end" {
			st := strings.ToLower(strings.TrimSpace(p.Status))
			switch st {
			case "terminated", "archived":
				item.Status = PhaseCancelled
			default:
				item.Status = PhaseCompleted
				if maxVotes > 0 {
					for i := range item.Options {
						if item.Options[i].Votes == maxVotes {
							item.Options[i].Winner = true
							item.WinnerIDs = append(item.WinnerIDs, item.Options[i].ID)
						}
					}
				}
			}
			if item.EndedAt == "" {
				item.EndedAt = ts
			}
			item.EndsAt = ""
		}
		return item, true

	case "channel.prediction.begin", "channel.prediction.progress", "channel.prediction.lock", "channel.prediction.end":
		var p predictionEventPayload
		if err := json.Unmarshal(n.Event, &p); err != nil || strings.TrimSpace(p.Title) == "" {
			return nil, false
		}
		item := &ActiveItem{
			ID:        strings.TrimSpace(p.ID),
			Kind:      KindPrediction,
			Title:     clampRunes(p.Title, maxTitleRunes),
			Status:    PhaseActive,
			Options:   make([]Option, 0, len(p.Outcomes)),
			WinnerIDs: []string{},
			StartedAt: strings.TrimSpace(p.StartedAt),
			EndsAt:    strings.TrimSpace(p.LocksAt),
			EndedAt:   strings.TrimSpace(p.EndedAt),
			UpdatedAt: ts,
		}
		totalPoints := 0
		totalUsers := 0
		for i, o := range p.Outcomes {
			if i >= maxChoices {
				break
			}
			pts := max(0, o.ChannelPoints)
			users := max(0, o.Users)
			totalPoints += pts
			totalUsers += users
			top := ""
			if len(o.TopPredictors) > 0 {
				top = strings.TrimSpace(o.TopPredictors[0].UserName)
				if top == "" {
					top = strings.TrimSpace(o.TopPredictors[0].UserLogin)
				}
				top = clampRunes(top, 48)
			}
			id := strings.TrimSpace(o.ID)
			if id == "" {
				id = string(rune('a' + i))
			}
			item.Options = append(item.Options, Option{
				ID:            id,
				Title:         clampRunes(o.Title, maxChoiceRunes),
				Color:         predictionColor(o.Color, i),
				ChannelPoints: pts,
				Users:         users,
				TopPredictor:  top,
			})
		}
		item.TotalPoints = totalPoints
		item.TotalUsers = totalUsers
		for i := range item.Options {
			if totalPoints > 0 {
				item.Options[i].Percent = round1(float64(item.Options[i].ChannelPoints) * 100 / float64(totalPoints))
				if item.Options[i].ChannelPoints > 0 {
					item.Options[i].Odds = round1(float64(totalPoints) / float64(item.Options[i].ChannelPoints))
				}
			} else if totalUsers > 0 {
				item.Options[i].Percent = round1(float64(item.Options[i].Users) * 100 / float64(totalUsers))
			}
		}
		switch n.SubscriptionType {
		case "channel.prediction.lock":
			item.Status = PhaseLocked
			item.EndsAt = ""
		case "channel.prediction.end":
			st := strings.ToLower(strings.TrimSpace(p.Status))
			switch st {
			case "canceled", "cancelled":
				item.Status = PhaseCancelled
			default:
				item.Status = PhaseCompleted
				winID := strings.TrimSpace(p.WinningOutcomeID)
				if winID != "" {
					for i := range item.Options {
						if item.Options[i].ID == winID {
							item.Options[i].Winner = true
							item.WinnerIDs = append(item.WinnerIDs, item.Options[i].ID)
						}
					}
				}
			}
			if item.EndedAt == "" {
				item.EndedAt = ts
			}
			item.EndsAt = ""
		}
		return item, true

	default:
		return nil, false
	}
}
