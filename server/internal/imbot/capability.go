package imbot

import "context"

// GroupMessageCapability describes whether a channel adapter/platform can
// deliver group messages that do NOT mention the Bot. Observe mode needs this
// to decide between "record ambient chatter" and "degrade to mention-only".
type GroupMessageCapability struct {
	// PlatformSupported is the static per-platform answer: can this platform be
	// configured to deliver every group message? It does not depend on the
	// operator's current channel settings.
	PlatformSupported bool `json:"platform_supported"`
	// ReceiveAllGroupMessages is the effective result after combining platform
	// capability with the channel's explicit operator override.
	ReceiveAllGroupMessages bool `json:"receive_all_group_messages"`
	// RequiresPermission names the platform capability/permission an operator
	// must enable for ambient group message delivery.
	RequiresPermission string `json:"requires_permission,omitempty"`
	// Reason explains why ambient delivery is unavailable. Empty when effective
	// ReceiveAllGroupMessages is true.
	Reason string `json:"reason,omitempty"`
}

// GroupMessageCapabilityProvider is an optional adapter capability that can
// determine group-message delivery capability from the decrypted credential
// (e.g. inspecting app scopes). Adapters that do not implement it fall back to
// the service's static platform capability table.
type GroupMessageCapabilityProvider interface {
	GroupMessageCapability(ctx context.Context, cred Credential) GroupMessageCapability
}

// DefaultGroupMessageCapability is the static per-platform capability table
// used when an adapter does not implement GroupMessageCapabilityProvider. It
// reports whether the platform can be configured to deliver all group messages
// (and what permission that needs). The operator still has to opt a channel in;
// a channel override defaults to false.
func DefaultGroupMessageCapability(channelType ChannelType) GroupMessageCapability {
	switch channelType {
	case ChannelLark:
		return GroupMessageCapability{
			PlatformSupported:  true,
			RequiresPermission: "im:message.group_msg（获取群组中所有消息权限，并在开发者后台开启接收群内全部消息）",
			Reason:             "channel_not_configured_for_all_group_messages",
		}
	case ChannelDingTalk:
		return GroupMessageCapability{
			PlatformSupported:  true,
			RequiresPermission: "钉钉应用机器人需开通群聊消息读取权限",
			Reason:             "channel_not_configured_for_all_group_messages",
		}
	case ChannelWework:
		return GroupMessageCapability{
			PlatformSupported:  true,
			RequiresPermission: "企业微信自建应用需配置群消息接收权限",
			Reason:             "channel_not_configured_for_all_group_messages",
		}
	case ChannelTelegram:
		return GroupMessageCapability{
			PlatformSupported:  true,
			RequiresPermission: "在 BotFather 关闭 privacy mode 后才会收到群内非 @ 消息",
			Reason:             "channel_not_configured_for_all_group_messages",
		}
	case ChannelWechat:
		return GroupMessageCapability{
			PlatformSupported: false,
			Reason:            "微信个人号 iLink 不支持接收群内全部消息，已降级为仅 @ 触发",
		}
	default:
		return GroupMessageCapability{
			PlatformSupported: false,
			Reason:            "unsupported_channel_platform",
		}
	}
}
