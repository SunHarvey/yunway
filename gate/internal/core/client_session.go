package core

import (
	"errors"
	"strings"

	"yunway/gate/internal/store"
	"yunway/gate/internal/token"
)

// AuthenticateClient returns the authoritative state used to validate the signed bearer.
// Credential and grant selection can then use the same read as session validation.
func (c *Core) AuthenticateClient(bearer string, allowExpired bool) (*store.State, token.AccessClaims, error) {
	claims, err := c.Signer.ParseAccess(bearer, token.KindClient, c.Now())
	if err != nil && !errors.Is(err, token.ErrExpired) {
		return nil, claims, store.ErrSessionRevoked
	}
	st, err := c.CurrentClientState(claims, allowExpired)
	return st, claims, err
}

// CurrentClientState rechecks previously authenticated claims, including after a blocking operation.
// Only reauth may accept a naturally expired bearer, never a superseded one.
func (c *Core) CurrentClientState(claims token.AccessClaims, allowExpired bool) (*store.State, error) {
	st, err := c.Store.ReadCurrent()
	if err != nil {
		return nil, err
	}
	if err := store.CheckClientSession(st.UserByID(claims.UserID), claims.Session, claims.Gen); err != nil {
		return nil, err
	}
	if !allowExpired && !c.Now().Before(claims.Expiry) {
		return nil, store.ErrSessionExpired
	}
	return st, nil
}

// ClientLogin commits the new session only after all factors pass. Reauth
// instead compares and retains the presented session in that same transaction.
func (c *Core) ClientLogin(username, pw, code, ip string, prior *token.AccessClaims) (*store.User, string, token.AccessClaims, error) {
	var bearer string
	var claims token.AccessClaims
	action := "client.login"
	if prior != nil {
		st, err := c.CurrentClientState(*prior, true)
		if err != nil {
			return nil, "", claims, err
		}
		if !strings.EqualFold(strings.TrimSpace(username), st.UserByID(prior.UserID).Username) {
			return nil, "", claims, ErrInvalidLogin
		}
		action = "client.reauth"
	}
	u, err := c.login(username, pw, code, ip, false, action, func(verified *store.User, step int64) (*store.User, error) {
		var current *store.User
		err := c.Store.Update(func(st *store.State) error {
			current = st.UserByID(verified.ID)
			if prior != nil {
				if prior.UserID != verified.ID {
					return ErrInvalidLogin
				}
				if err := store.CheckClientSession(current, prior.Session, prior.Gen); err != nil {
					return err
				}
			}
			if err := verifyLoginCurrent(current, verified); err != nil {
				return err
			}
			if err := consumeTOTPStep(current, step); err != nil {
				return err
			}
			if prior == nil {
				if current.ClientSession == ^uint64(0) {
					return errors.New("client session counter exhausted")
				}
				current.ClientSession++
			}
			var err error
			bearer, claims, err = c.Signer.IssueClientAccess(current.ID, current.TokenGen, current.ClientSession, c.Cfg.Security.ClientSessionTTL.Duration, c.Now())
			return err
		})
		return current, err
	})
	if err != nil {
		return nil, "", token.AccessClaims{}, err
	}
	if prior == nil && c.Proxy != nil {
		// Commit first, then wait for connected peers to close only older sessions.
		// Local reconciliation covers a missed IPC notification or a writer crash.
		if err := c.Proxy.Supersede(u.ID, claims.Session); err != nil {
			c.Log.Warn("通知其他 Gate 断开旧客户端会话失败", "err", err)
			// The epoch already committed; never roll it back over a newer login.
			// Do not return a successful takeover while a worker has not acknowledged.
			return nil, "", token.AccessClaims{}, err
		}
	}
	return u, bearer, claims, nil
}

// IssueClientConnToken binds the ticket to the request's authenticated session,
// not to whichever client happens to be current after the Windows probe.
func (c *Core) IssueClientConnToken(claims token.AccessClaims, serverID, ip string) (string, error) {
	if err := c.Store.CheckClientConnection(claims.UserID, serverID, claims.Session, claims.Gen, claims.Expiry, c.Now); err != nil {
		return "", err
	}
	ticket, _, err := c.Signer.IssueSessionConn(claims.UserID, serverID, ip, claims.Session, claims.Gen, c.Cfg.Security.ConnTokenTTL.Duration, c.Now())
	return ticket, err
}

func (c *Core) ClientSessionEpochs() (map[string]uint64, error) {
	st, err := c.Store.ReadCurrent()
	if err != nil {
		return nil, err
	}
	epochs := make(map[string]uint64, len(st.Users))
	for _, u := range st.Users {
		epochs[u.ID] = u.ClientSession
	}
	return epochs, nil
}
