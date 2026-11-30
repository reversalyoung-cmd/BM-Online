package main

import (
	"fmt"
	"time"

	"github.com/skip2/go-qrcode"
)

// startLogin requests a QR code and switches to the login view.
//
// startLogin 获取二维码并切换到登录视图。
func (o *Media) startLogin() {
	o.view = onlineViewQR
	o.qrKey = ""
	o.qrCells = nil
	o.qrMessage = uiText("Requesting QR code...", "正在获取二维码...")
	o.qrPolled = time.Now()
	o.redraw()
	o.app.goSafe("login qr", func() {
		key, err := o.client.LoginQRKey()
		o.app.enqueueAction(func() {
			if o.view != onlineViewQR {
				return
			}
			if err != nil {
				o.qrMessage = uiText("Failed to get QR code: ", "获取二维码失败：") + err.Error()
				o.redraw()
				return
			}
			qr, qrErr := qrcode.New(o.client.LoginQRURL(key), qrcode.Low)
			if qrErr != nil {
				o.qrMessage = uiText("Failed to render QR code: ", "生成二维码失败：") + qrErr.Error()
				o.redraw()
				return
			}
			o.qrKey = key
			o.qrCells = qr.Bitmap()
			o.qrMessage = uiText("Scan with the NetEase Cloud Music app", "请用网易云音乐 App 扫码")
			o.qrPolled = time.Now()
			o.redraw()
		})
	})
}

// qrExpires returns the expiry moment of the current QR code.
//
// qrExpires 返回当前二维码的过期时刻。
func (o *Media) qrExpires() time.Time {
	return o.qrPolled.Add(3 * time.Minute)
}

// Tick drives the QR login polling and the footer display timers.
//
// Tick 驱动二维码登录轮询与页脚显示计时器。
func (o *Media) Tick() {
	if o.sortDisplayTimer > 0 {
		o.sortDisplayTimer--
	}
	if o.nameDisplayTimer > 0 {
		o.nameDisplayTimer--
	}
	if o.view != onlineViewQR || o.qrKey == "" || o.qrPolling {
		return
	}
	if time.Since(o.qrPolled) < qrPollIntervalMs*time.Millisecond {
		return
	}
	if time.Now().After(o.qrExpires()) {
		o.qrMessage = uiText("QR code expired, go back and retry", "二维码已过期，请返回重试")
		o.qrKey = ""
		o.redraw()
		return
	}
	o.qrPolling = true
	o.qrPolled = time.Now()
	key := o.qrKey
	o.app.goSafe("login poll", func() {
		code, err := o.client.LoginQRCheck(key)
		o.app.enqueueAction(func() {
			o.qrPolling = false
			o.applyQRCode(code, err)
		})
	})
}

// applyQRCode updates the login view from a poll result.
//
// applyQRCode 根据轮询结果更新登录视图。
func (o *Media) applyQRCode(code int, err error) {
	if o.view != onlineViewQR {
		return
	}
	if err != nil {
		o.qrMessage = uiText("Failed to query login status: ", "查询登录状态失败：") + err.Error()
		o.redraw()
		return
	}
	switch code {
	case 801:
		o.qrMessage = uiText("Waiting for scan", "等待扫描")
	case 802:
		o.qrMessage = uiText("Scanned, confirm on the phone", "已扫描，请在手机上确认")
	case 803:
		o.finishLogin()
		return
	case 800:
		o.qrMessage = uiText("QR code expired, go back and retry", "二维码已过期，请返回重试")
		o.qrKey = ""
	default:
		o.qrMessage = fmt.Sprintf(uiText("Login status code %d", "登录状态码 %d"), code)
	}
	o.redraw()
}

// finishLogin persists the cookies, returns to the tree and loads the account
// playlist list.
//
// finishLogin 保存 cookie，返回树并加载账号歌单列表。
func (o *Media) finishLogin() {
	if err := o.client.Save(); err != nil {
		l.Warnf("failed to save netease cookies: %v\n\n警告: 保存网易云 cookie 失败: %v", err, err)
	}
	o.view = onlineViewTree
	o.qrKey = ""
	o.qrCells = nil
	o.setStatus(uiText("Logged in", "登录成功"))
	o.refreshUser()
}

// logout clears the login session and rebuilds the root. Cached playlists stay
// browsable.
//
// logout 清除登录状态并重建根层。已缓存的歌单仍可浏览。
func (o *Media) logout() {
	if err := o.client.Logout(); err != nil {
		o.setStatus(uiText("Failed to log out: ", "退出登录失败：") + err.Error())
		return
	}
	o.index.ResetFailed()
	o.setStatus(uiText("Logged out", "已退出登录"))
	o.rebuildRoot()
}
