//! 全局快捷键：主窗口切换 + 连接位置快捷键（Ctrl/Cmd+Shift+1..9
//! 开第 N 个已保存连接、0 切换 picker），按 config 注册。
//!
//! 用 `on_shortcut`（注册时直接绑 per-shortcut handler），不靠 `sc.to_string()` 字符串
//! 匹配——global-hotkey 的 Display 产出 "shift+control+a"（小写、control 非 ctrl、顺序
//! shift 在前），与 config 的 "Ctrl+Shift+N" 比字符串永不相等。on_shortcut 经
//! HotKeyId 派发（tauri-plugin-global-shortcut lib.rs 的 dispatch 按 id 查表调
//! shortcut.handler），无格式依赖。

use tauri_plugin_global_shortcut::{GlobalShortcutExt, ShortcutState};

use crate::config::default_window_accelerator;

/// 只在按下沿触发：global-hotkey 对一次物理按键会先发 Pressed、松开时再发
/// Released，handler 若不过滤状态会把 toggle 类动作连打两次（按下即又被松开
/// 事件关闭，表现为「按了没反应」）。 Released 一律忽略。
fn pressed(ev: ShortcutState) -> bool {
    ev == ShortcutState::Pressed
}

/// 位置连接快捷键的修饰符前缀：macOS 用 Cmd+Shift，其余 Ctrl+Shift
/// （与 v1 connhotkey.go connHotkeyModifierPrefix 一致）。global-hotkey from_str
/// 大小写不敏感，这里用小写。
fn conn_prefix() -> &'static str {
    if cfg!(target_os = "macos") { "cmd+shift+" } else { "ctrl+shift+" }
}

/// 构造 global-shortcut 插件。handler 走 per-shortcut on_shortcut，插件级无 handler。
pub fn plugin() -> tauri::plugin::TauriPlugin<tauri::Wry> {
    tauri_plugin_global_shortcut::Builder::new().build()
}

/// 按当前 config 应用快捷键：先注销全部再注册，幂等。
pub fn apply_hotkeys(app: &tauri::AppHandle, cfg: &crate::config::DesktopConfig) {
    let gs = app.global_shortcut();
    let _ = gs.unregister_all();

    // 主窗口切换（默认 Ctrl/Cmd+Shift+N）
    if cfg.hotkey.toggle_window_enabled {
        let accel = if cfg.hotkey.toggle_window.trim().is_empty() {
            default_window_accelerator()
        } else {
            cfg.hotkey.toggle_window.clone()
        };
        if let Err(e) = gs.on_shortcut(accel.as_str(), |app, _sc, _ev| {
            if pressed(_ev.state) { crate::commands::toggle_main_window(app); }
        }) {
            eprintln!("register window hotkey {accel} failed: {e}");
        }
    }

    // 位置连接快捷键 Ctrl/Cmd+Shift+1..9（开第 N 个已保存连接）+ 0（toggle picker）。
    // 固定键，非配置项；单个被 OS 占则跳过。位置每次按键实时从 config 快照解析。
    let prefix = conn_prefix();
    for n in 1u32..=9 {
        let spec = format!("{prefix}{n}");
        if let Err(e) = gs.on_shortcut(spec.as_str(), move |app, _sc, _ev| {
            if pressed(_ev.state) { crate::commands::connect_by_position(app, n); }
        }) {
            eprintln!("register connection hotkey {spec} failed: {e}");
        }
    }
    let zero = format!("{prefix}0");
    if let Err(e) = gs.on_shortcut(zero.as_str(), |app, _sc, _ev| {
        if pressed(_ev.state) { crate::commands::toggle_picker(app); }
    }) {
        eprintln!("register picker hotkey {zero} failed: {e}");
    }
}
