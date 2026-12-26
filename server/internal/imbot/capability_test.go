package imbot

import "testing"

func TestDefaultGroupMessageCapabilityPerPlatform(t *testing.T) {
	for _, ch := range []ChannelType{ChannelLark, ChannelDingTalk, ChannelWework, ChannelTelegram} {
		cap := DefaultGroupMessageCapability(ch)
		if !cap.PlatformSupported {
			t.Errorf("%s: platform should support configurable all-group delivery", ch)
		}
		if cap.RequiresPermission == "" {
			t.Errorf("%s: expected a documented permission requirement", ch)
		}
		if cap.ReceiveAllGroupMessages {
			t.Errorf("%s: operator override must default off", ch)
		}
	}
	if DefaultGroupMessageCapability(ChannelLark).RequiresPermission == DefaultGroupMessageCapability(ChannelDingTalk).RequiresPermission {
		t.Error("lark and dingtalk should document their own permissions")
	}
	wx := DefaultGroupMessageCapability(ChannelWechat)
	if wx.PlatformSupported || wx.ReceiveAllGroupMessages {
		t.Errorf("wechat must degrade to mention-only, got %+v", wx)
	}
	if wx.Reason == "" {
		t.Error("wechat degradation must state a reason")
	}
}
