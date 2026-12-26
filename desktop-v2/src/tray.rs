//! 系统托盘：图标 + 菜单（显示/重启 server、连接管理、退出），
//! 并随连接变化重建（rebuild_tray）。左键单击 → 显示主窗口。

use tauri::menu::{Menu, MenuItem, PredefinedMenuItem, Submenu};
use tauri::tray::{MouseButton, MouseButtonState, TrayIcon, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Manager};

use crate::i18n;
use crate::state::{AppMeta, CfgState, ConnState, DiscoverState, ServerState};

/// 位置快捷键标签（Ctrl/Cmd+Shift+<n>），与 v1 connhotkey.go connHotkeyLabel 一致。
fn conn_hotkey_label(pos: u32) -> String {
    let prefix = if cfg!(target_os = "macos") {
        "Cmd+Shift+"
    } else {
        "Ctrl+Shift+"
    };
    format!("{prefix}{pos}")
}

/// 托盘菜单项动作。动态项（连接/发现节点）的 id 带参数后缀，按前缀拆分。
#[derive(Debug, PartialEq, Eq)]
enum TrayAction {
    Show,
    Restart,
    Picker,
    Runners,
    Mobile,
    FocusConnection(String),
    ConnectSaved(String),
    ConnectDiscovered { host: String, port: u16 },
    CloseConnection(String),
    Quit,
    Unknown,
}

/// 解析菜单项 id。动态前缀必须先于精确匹配处理：
/// `conn-focus:<key>`、`saved-conn:<id>`、`discovered-conn:<host>|<port>`、
/// `conn-close:<key>`。
fn parse_menu_action(id: &str) -> TrayAction {
    if let Some(key) = id.strip_prefix("conn-focus:").filter(|s| !s.is_empty()) {
        return TrayAction::FocusConnection(key.to_string());
    }
    if let Some(id) = id.strip_prefix("saved-conn:").filter(|s| !s.is_empty()) {
        return TrayAction::ConnectSaved(id.to_string());
    }
    if let Some(rest) = id.strip_prefix("discovered-conn:").filter(|s| !s.is_empty()) {
        if let Some((host, port)) = rest.rsplit_once('|') {
            if !host.is_empty() {
                if let Ok(port) = port.parse::<u16>() {
                    return TrayAction::ConnectDiscovered {
                        host: host.to_string(),
                        port,
                    };
                }
            }
        }
        return TrayAction::Unknown;
    }
    if let Some(key) = id.strip_prefix("conn-close:").filter(|s| !s.is_empty()) {
        return TrayAction::CloseConnection(key.to_string());
    }
    match id {
        "show" => TrayAction::Show,
        "restart" => TrayAction::Restart,
        "picker" => TrayAction::Picker,
        "runners" => TrayAction::Runners,
        "mobile" => TrayAction::Mobile,
        "quit" => TrayAction::Quit,
        _ => TrayAction::Unknown,
    }
}

/// 构建托盘（首次）或重建菜单。id "main-tray" 复用。
pub fn build_tray(app: &AppHandle) -> tauri::Result<TrayIcon> {
    let menu = build_menu(app)?;
    // 用内嵌 512 appicon.png（高 DPI 清晰，对齐 v1），而非 default_window_icon。
    let icon = crate::windows::app_icon();

    let tray = TrayIconBuilder::with_id("main-tray")
        .icon(icon)
        .tooltip(i18n::app_name(&app.state::<AppMeta>().lang))
        .menu(&menu)
        .show_menu_on_left_click(false)
        .on_menu_event(|app, event| {
            // 带参数的菜单项 id 是 "<前缀>:<参数>"（如 saved-conn:conn-123），
            // 必须先按前缀解析；早期 match 精确匹配 "saved-conn" 永远命中不了，
            // 导致点击其它节点/聚焦/关闭全部静默无效。
            match parse_menu_action(event.id().as_ref()) {
                TrayAction::Show => show_main_closure(app.clone())(),
                TrayAction::Restart => {
                    let _ = crate::commands::restart_server(app);
                }
                TrayAction::Picker => crate::commands::open_picker(app),
                TrayAction::Runners => crate::commands::open_runners(app),
                TrayAction::Mobile => crate::commands::open_mobile_access(app),
                TrayAction::FocusConnection(key) => {
                    crate::commands::focus_connection(app, &key);
                }
                TrayAction::ConnectSaved(id) => {
                    if let Err(e) = crate::commands::connect_by_id_internal(app, &id) {
                        crate::boot_log(format!("tray connect saved-conn {id} failed: {e}"));
                    }
                }
                TrayAction::ConnectDiscovered { host, port } => {
                    if let Err(e) = crate::commands::connect_to_address_internal(app, &host, port) {
                        crate::boot_log(format!(
                            "tray connect discovered-conn {host}:{port} failed: {e}"
                        ));
                    }
                }
                TrayAction::CloseConnection(key) => {
                    crate::commands::close_connection(app, &key);
                }
                TrayAction::Quit => app.exit(0),
                TrayAction::Unknown => {}
            }
        })
        .on_tray_icon_event(|tray, event| {
            if let TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                let app = tray.app_handle();
                show_main_closure(app.clone())();
            }
        })
        .build(app)?;

    Ok(tray)
}

fn show_main_closure(app: AppHandle) -> impl Fn() + Send + 'static {
    move || {
        let _ = crate::commands::show_main_window(&app);
    }
}

/// 构建当前菜单：本地块 + 活跃连接子菜单 + 未激活的已保存连接 + mDNS 发现
/// + picker（带快捷键标签）+ 移动接入 + 退出。对应 v1 app.go RebuildTray。
pub fn build_menu(app: &AppHandle) -> tauri::Result<Menu<tauri::Wry>> {
    use tauri::menu::IsMenuItem;

    let lang = app.state::<AppMeta>().lang.clone();
    let owned = app.state::<ServerState>().is_owned();
    let saved = app.state::<CfgState>().snapshot().connections;
    let active: std::collections::HashMap<String, crate::state::ConnInfo> =
        app.state::<ConnState>().snapshot();
    let discovered = app.state::<DiscoverState>().snapshot();

    // 前 9 个已保存连接的位置→key 映射，用于快捷键后缀标签。
    let mut pos_by_key: std::collections::HashMap<String, u32> = std::collections::HashMap::new();
    for (i, c) in saved.iter().enumerate() {
        if i >= 9 {
            break;
        }
        let k = crate::config::key_for(&c.host, c.port);
        pos_by_key.entry(k).or_insert((i + 1) as u32);
    }
    let shortcut_suffix = |key: &str| -> String {
        pos_by_key
            .get(key)
            .map(|p| format!("  {}", conn_hotkey_label(*p)))
            .unwrap_or_default()
    };

    let show = MenuItem::with_id(app, "show", "Show Niuniu", true, None::<&str>)?;
    let restart = MenuItem::with_id(app, "restart", "Restart Server", owned, None::<&str>)?;
    let sep1 = PredefinedMenuItem::separator(app)?;

    let runners = MenuItem::with_id(
        app,
        "runners",
        format!("{}…", i18n::t_runners(&lang)),
        true,
        None::<&str>,
    )?;
    let picker = MenuItem::with_id(
        app,
        "picker",
        format!("连接其他节点 / 管理连接…  {}", conn_hotkey_label(0)),
        true,
        None::<&str>,
    )?;
    let mobile = MenuItem::with_id(app, "mobile", "移动接入…", true, None::<&str>)?;
    let sep2 = PredefinedMenuItem::separator(app)?;
    let quit = MenuItem::with_id(app, "quit", "Quit", true, None::<&str>)?;
    let discovered_header =
        MenuItem::with_id(app, "discovered-header", "Discovered", false, None::<&str>)?;

    let sep_nodes = PredefinedMenuItem::separator(app)?;
    let sep_tail = PredefinedMenuItem::separator(app)?;

    let mut items: Vec<&dyn IsMenuItem<tauri::Wry>> =
        vec![&show, &restart, &sep1, &runners, &sep_nodes];

    // 活跃连接子菜单
    let mut subs: Vec<Submenu<tauri::Wry>> = Vec::new();
    let mut active_keys: Vec<String> = active.keys().cloned().collect();
    active_keys.sort();
    for key in &active_keys {
        if let Some(info) = active.get(key) {
            subs.push(connection_submenu(app, key, info, shortcut_suffix(key))?);
        }
    }
    items.extend(subs.iter().map(|s| s as &dyn IsMenuItem<tauri::Wry>));

    // 未激活的已保存连接（点击直连）
    let mut saved_items: Vec<MenuItem<tauri::Wry>> = Vec::new();
    for c in &saved {
        let key = crate::config::key_for(&c.host, c.port);
        if active.contains_key(&key) {
            continue;
        }
        let label = format!("{} ({}){}", c.name, key, shortcut_suffix(&key));
        saved_items.push(MenuItem::with_id(
            app,
            format!("saved-conn:{}", c.id),
            label,
            true,
            None::<&str>,
        )?);
    }
    items.extend(saved_items.iter().map(|m| m as &dyn IsMenuItem<tauri::Wry>));

    // mDNS 发现的实例
    let mut disc_items: Vec<MenuItem<tauri::Wry>> = Vec::new();
    if !discovered.is_empty() {
        items.push(&discovered_header);
        for inst in &discovered {
            let name = if inst.hostname.is_empty() {
                inst.host.clone()
            } else {
                inst.hostname.clone()
            };
            let label = format!("  {} ({})", name, inst.host);
            disc_items.push(MenuItem::with_id(
                app,
                format!("discovered-conn:{}|{}", inst.host, inst.port),
                label,
                true,
                None::<&str>,
            )?);
        }
        items.extend(disc_items.iter().map(|m| m as &dyn IsMenuItem<tauri::Wry>));
    }

    items.push(&picker);
    items.push(&sep_tail);
    items.push(&mobile);
    items.push(&sep2);
    items.push(&quit);

    Menu::with_items(app, &items)
}

fn connection_submenu(
    app: &AppHandle,
    key: &str,
    info: &crate::state::ConnInfo,
    shortcut: String,
) -> tauri::Result<Submenu<tauri::Wry>> {
    let focus = MenuItem::with_id(app, format!("conn-focus:{key}"), "聚焦", true, None::<&str>)?;
    let sep = PredefinedMenuItem::separator(app)?;
    let close = MenuItem::with_id(
        app,
        format!("conn-close:{key}"),
        "关闭连接",
        true,
        None::<&str>,
    )?;
    let items: Vec<&dyn tauri::menu::IsMenuItem<tauri::Wry>> = vec![&focus, &sep, &close];
    Submenu::with_items(
        app,
        format!("● {} ({}:{}){}", info.name, info.host, info.port, shortcut),
        true,
        &items,
    )
}

/// 重建托盘（连接增删/connect 后调用）。托盘已存在则只换菜单。
/// muda 托盘/菜单窗口建在主线程、操作有线程亲和性：非主线程调用（boot 线程
/// server ready 后）统一派发主线程，避免跨线程 SendMessage 卡等。
pub fn rebuild_tray(app: &AppHandle) {
    if std::thread::current().name() != Some("main") {
        let app2 = app.clone();
        let _ = app.run_on_main_thread(move || rebuild_tray(&app2));
        return;
    }
    if let Some(tray) = app.tray_by_id("main-tray") {
        if let Ok(menu) = build_menu(app) {
            let _ = tray.set_menu(Some(menu));
        }
        let lang = app.state::<AppMeta>().lang.clone();
        let n = app.state::<ConnState>().snapshot().len();
        let tip = if n > 0 {
            format!("{} — {} active", i18n::app_name(&lang), n)
        } else {
            i18n::app_name(&lang).to_string()
        };
        let _ = tray.set_tooltip(Some(&tip));
    }
}

#[cfg(test)]
mod tests {
    use super::TrayAction::*;
    use super::*;

    #[test]
    fn parses_static_menu_items() {
        assert_eq!(parse_menu_action("show"), Show);
        assert_eq!(parse_menu_action("restart"), Restart);
        assert_eq!(parse_menu_action("picker"), Picker);
        assert_eq!(parse_menu_action("runners"), Runners);
        assert_eq!(parse_menu_action("mobile"), Mobile);
        assert_eq!(parse_menu_action("quit"), Quit);
        assert_eq!(parse_menu_action("unknown"), Unknown);
    }

    #[test]
    fn parses_prefixed_menu_items_with_arguments() {
        assert_eq!(
            parse_menu_action("saved-conn:conn-12345"),
            ConnectSaved("conn-12345".into())
        );
        assert_eq!(
            parse_menu_action("conn-focus:example.com:8080"),
            FocusConnection("example.com:8080".into())
        );
        assert_eq!(
            parse_menu_action("conn-close:example.com:8080"),
            CloseConnection("example.com:8080".into())
        );
        assert_eq!(
            parse_menu_action("discovered-conn:192.168.1.8|8080"),
            ConnectDiscovered {
                host: "192.168.1.8".into(),
                port: 8080
            }
        );
        // 裸前缀没有参数 → 忽略，绝不能把空 id 当成连接。
        assert_eq!(parse_menu_action("saved-conn:"), Unknown);
        assert_eq!(parse_menu_action("conn-focus:"), Unknown);
        assert_eq!(parse_menu_action("conn-close:"), Unknown);
        assert_eq!(parse_menu_action("saved-conn"), Unknown);
        assert_eq!(parse_menu_action("discovered-conn:bad"), Unknown);
        assert_eq!(parse_menu_action("discovered-conn:host|notaport"), Unknown);
    }
}
