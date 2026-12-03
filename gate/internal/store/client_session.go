package store

import "errors"

var (
	ErrSessionReplaced = errors.New("此账号已在其他客户端登录")
	ErrSessionExpired  = errors.New("登录已过期，请验证当前账号")
	ErrSessionRevoked  = errors.New("登录凭证已撤销，请重新登录")
)

// CheckClientSession is independent of bearer expiry: RDP and reauth use the
// same session identity even when an access bearer expires naturally.
func CheckClientSession(u *User, session uint64, gen uint32) error {
	if u != nil && session != 0 && u.ClientSession > session {
		return ErrSessionReplaced
	}
	if u == nil || session == 0 || u.ClientSession != session || u.Disabled || u.TokenGen != gen {
		return ErrSessionRevoked
	}
	return nil
}
