//! Tauri 命令（内嵌前端经 window.__TAURI__.core.invoke 调用）与供托盘/快捷键
//! 复用的窗口动作。功能面与 Wails 版 connwin.go / hotkeywin.go 对齐。

use std::time::{SystemTime, UNIX_EPOCH};

use serde::Serialize;
use tauri::Manager;

use crate::config;
use crate::server;
use crate::state::{AppMeta, CfgState, ConnInfo, ConnState, DiscoverState, ServerState};
use crate::windows;

// ─── 连接管理 ──────────────────────────────────────────────────────────────

#[derive(Debug, Clone, Serialize)]
pub struct ConnView {
    pub id: String,
    pub name: String,
    pub host: String,
    pub port: u16,
    pub is_default: bool,
}

fn conn_view(c: &config::Connection) -> ConnView {
    ConnView {
        id: c.id.clone(),
        name: c.name.clone(),
        host: c.host.clone(),
        port: c.port,
        is_default: c.is_default,
    }
}

fn new_id(prefix: &str) -> String {
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    format!("{prefix}-{nanos}")
}

fn save_cfg(app: &tauri::AppHandle) {
    let cfg = app.state::<CfgState>().snapshot();
    config::save(&cfg);
}

/// 已保存连接列表。
#[tauri::command]
pub fn get_connections(app: tauri::AppHandle) -> Vec<ConnView> {
    app.state::<CfgState>()
        .snapshot()
        .connections
        .iter()
        .map(conn_view)
        .collect()
}

/// 活跃连接 key 列表（"host:port"）。
#[tauri::command]
pub fn get_active_connections(app: tauri::AppHandle) -> Vec<String> {
    app.state::<ConnState>().snapshot().into_keys().collect()
}

/// mDNS 发现实例。
#[tauri::command]
pub fn get_discovered_instances(app: tauri::AppHandle) -> Vec<crate::discovery::Instance> {
    app.state::<DiscoverState>().snapshot()
}

/// 新增/保存连接。port=0 表示按 URL/scheme 默认。
#[tauri::command]
pub fn add_connection(
    app: tauri::AppHandle,
    name: String,
    host: String,
    port: u16,
) -> Result<ConnView, String> {
    let host = host.trim().to_string();
    if host.is_empty() {
        return Err("host is required".into());
    }
    let id = new_id("conn");
    let display = if name.trim().is_empty() {
        host.clone()
    } else {
        name.trim().to_string()
    };
    {
        let st = app.state::<CfgState>();
        let mut cfg = st.lock();
        if cfg
            .connections
            .iter()
            .any(|c| c.host == host && c.port == port)
        {
            return Err(format!("connection {host}:{port} already exists"));
        }
        let is_default = cfg.connections.is_empty();
        cfg.connections.push(config::Connection {
            id: id.clone(),
            name: display,
            host,
            port,
            is_default,
            created_at: None,
        });
    }
    save_cfg(&app);
    crate::tray::rebuild_tray(&app);
    Ok(conn_view(
        &app.state::<CfgState>()
            .snapshot()
            .connections
            .iter()
            .find(|c| c.id == id)
            .unwrap(),
    ))
}

/// 删除连接（同时关闭其已打开的窗口，对应 v1 connwin.go RemoveConnection）。
#[tauri::command]
pub fn remove_connection(app: tauri::AppHandle, id: String) -> Result<(), String> {
    let mut removed_key: Option<String> = None;
    {
        let st = app.state::<CfgState>();
        let mut cfg = st.lock();
        if let Some(pos) = cfg.connections.iter().position(|c| c.id == id) {
            let c = cfg.connections.remove(pos);
            removed_key = Some(config::key_for(&c.host, c.port));
        }
    }
    if let Some(key) = removed_key {
        // 关闭已打开的窗口（关闭钩子会清理 ConnState 并 rebuild tray）。
        let label = config::window_label_for_key(&key);
        if let Some(win) = app.get_webview_window(&label) {
            let _ = win.close();
        } else {
            // 没开窗口：直接落盘 + 重建。
            save_cfg(&app);
            app.state::<ConnState>().remove(&key);
            crate::tray::rebuild_tray(&app);
        }
    }
    Ok(())
}

/// 调整连接在列表中的顺序（决定 Ctrl/Cmd+Shift+1..9 快捷位）。
#[tauri::command]
pub fn move_connection(app: tauri::AppHandle, id: String, delta: i32) -> Result<(), String> {
    {
        let st = app.state::<CfgState>();
        let mut cfg = st.lock();
        let len = cfg.connections.len();
        if let Some(pos) = cfg.connections.iter().position(|c| c.id == id) {
            let np = (pos as i32 + delta).clamp(0, len as i32 - 1) as usize;
            if np != pos {
                let c = cfg.connections.remove(pos);
                cfg.connections.insert(np, c);
            }
        }
    }
    save_cfg(&app);
    crate::tray::rebuild_tray(&app);
    Ok(())
}

/// 设置默认连接（对应 v1 SetDefaultConnection）。
#[tauri::command]
pub fn set_default_connection(app: tauri::AppHandle, id: String) -> Result<(), String> {
    {
        let st = app.state::<CfgState>();
        let mut cfg = st.lock();
        for c in cfg.connections.iter_mut() {
            c.is_default = c.id == id;
        }
    }
    save_cfg(&app);
    Ok(())
}

/// 按 ID 连接。
pub fn connect_by_id_internal(app: &tauri::AppHandle, id: &str) -> Result<bool, String> {
    let cfg = app.state::<CfgState>().snapshot();
    let Some(conn) = cfg.connections.iter().find(|c| c.id == id) else {
        return Err("connection not found".into());
    };
    connect_internal(
        app,
        &config::key_for(&conn.host, conn.port),
        &ConnInfo {
            name: conn.name.clone(),
            host: conn.host.clone(),
            port: conn.port,
        },
    )?;
    Ok(true)
}

#[tauri::command]
pub fn connect_by_id(app: tauri::AppHandle, id: String) -> Result<bool, String> {
    connect_by_id_internal(&app, &id)
}

#[tauri::command]
pub fn connect_from_picker(app: tauri::AppHandle, id: String) -> Result<bool, String> {
    let ok = connect_by_id_internal(&app, &id)?;
    if ok {
        hide_picker(&app);
    }
    Ok(ok)
}

/// 直连 host:port；若与某已保存连接匹配则复用其名称（对应 v1 ConnectToAddress）。
pub fn connect_to_address_internal(
    app: &tauri::AppHandle,
    host: &str,
    port: u16,
) -> Result<bool, String> {
    let name = app
        .state::<CfgState>()
        .snapshot()
        .connections
        .iter()
        .find(|c| c.host == host && c.port == port)
        .map(|c| c.name.clone())
        .unwrap_or_else(|| host.to_string());
    connect_internal(
        app,
        &config::key_for(host, port),
        &ConnInfo {
            name,
            host: host.to_string(),
            port,
        },
    )?;
    Ok(true)
}

#[tauri::command]
pub fn connect_to_address(app: tauri::AppHandle, host: String, port: u16) -> Result<bool, String> {
    connect_to_address_internal(&app, &host, port)
}

#[tauri::command]
pub fn connect_to_address_from_picker(
    app: tauri::AppHandle,
    host: String,
    port: u16,
) -> Result<bool, String> {
    let ok = connect_to_address_internal(&app, &host, port)?;
    if ok {
        hide_picker(&app);
    }
    Ok(ok)
}

fn connect_internal(app: &tauri::AppHandle, key: &str, info: &ConnInfo) -> Result<(), String> {
    let lang = app.state::<AppMeta>().lang.clone();
    app.state::<ConnState>()
        .insert(key.to_string(), info.clone());
    windows::open_connection_window(app, &lang, key, info).map_err(|e| e.to_string())?;
    crate::tray::rebuild_tray(app);
    Ok(())
}

fn hide_picker(app: &tauri::AppHandle) {
    if let Some(win) = app.get_webview_window("picker") {
        let _ = win.hide();
    }
}

/// 托盘菜单重建（picker 前端手动刷新用）。
#[tauri::command]
pub fn refresh_tray_menu(app: tauri::AppHandle) {
    crate::tray::rebuild_tray(&app);
}

// ─── 窗口动作（托盘 / 快捷键 / SSE 复用） ──────────────────────────────────

/// 显示窗口并带到前台（托盘/快捷键/单实例/聚焦连接统一入口）。
///
/// macOS 上 `show()` 只做 orderFront，不会激活应用，窗口仍可能被其他 app 压住；
/// 必须再调用 `set_focus()`（tao 实现为 makeKeyAndOrderFront +
/// activateIgnoringOtherApps）。若应用被 Cmd+H 隐藏，先 `app.show()` 取消隐藏。
/// 旧 Wails 版曾因 macOS 12.x 首次聚焦时 WebKit ServicesController 死锁而跳过
/// focus；该问题已由 Apple 在 13+ 修复，且此处均由用户主动操作触发（非启动
/// 首帧路径），因此统一执行聚焦。
pub fn reveal_window(app: &tauri::AppHandle, win: &tauri::WebviewWindow) {
    #[cfg(target_os = "macos")]
    {
        let _ = app.show();
    }
    #[cfg(not(target_os = "macos"))]
    let _ = app;
    let _ = win.show();
    let _ = win.unminimize();
    let _ = win.set_focus();
}

pub fn show_main_window(app: &tauri::AppHandle) {
    if let Some(win) = app.get_webview_window("main") {
        reveal_window(app, &win);
    }
}

pub fn toggle_main_window(app: &tauri::AppHandle) {
    if let Some(win) = app.get_webview_window("main") {
        if win.is_visible().unwrap_or(false) {
            let _ = win.hide();
        } else {
            show_main_window(app);
        }
    }
}

/// 确保 aux 窗口（picker/runners）存在并在独立线程创建+显示。
/// webview 创建绝不能在主线程同步执行：快捷键 handler 在主线程 WM_HOTKEY
/// wndproc 里跑、托盘菜单在主线程事件回调里跑、同步 command 也在主线程跑，
/// build() 里 WebView2 的异步初始化需要消息泵，嵌在回调里会挂死整个事件
/// 循环。线程内 build() 经事件循环 proxy 派发，主线程空闲时完成创建，
/// show/focus 消息排队按序执行。
fn spawn_aux_window(
    app: &tauri::AppHandle,
    create: impl FnOnce(&tauri::AppHandle) -> tauri::Result<tauri::WebviewWindow> + Send + 'static,
) {
    let app = app.clone();
    std::thread::spawn(move || {
        if let Ok(w) = create(&app) {
            windows::register_close_to_tray(&w, &app);
            // show/focus 经 dispatch_main：排队的主线程窗口任务可能落在另一
            // 创建的 WebView2 重入泵里被内联执行。
            crate::webview_gate::dispatch_main(&app, move || {
                let _ = w.show();
                let _ = w.set_focus();
            });
        }
    });
}

pub fn open_picker(app: &tauri::AppHandle) {
    if let Some(win) = app.get_webview_window("picker") {
        reveal_window(app, &win);
        return;
    }
    let lang = app.state::<AppMeta>().lang.clone();
    spawn_aux_window(app, move |a| windows::create_picker_window(a, &lang));
}

/// picker toggle（Ctrl/Cmd+Shift+0）：可见则隐藏，否则打开。对应 v1 TogglePickerWindow。
pub fn toggle_picker(app: &tauri::AppHandle) {
    match app.get_webview_window("picker") {
        Some(win) => {
            if win.is_visible().unwrap_or(false) {
                let _ = win.hide();
            } else {
                reveal_window(app, &win);
            }
        }
        None => {
            let lang = app.state::<AppMeta>().lang.clone();
            spawn_aux_window(app, move |a| windows::create_picker_window(a, &lang));
        }
    }
}

/// 位置快捷键：打开已保存连接列表中第 pos 个（1-based）。越界静默 no-op。
/// 每次按键实时快照列表（对应 v1 connhotkey.go connectByPosition）。
pub fn connect_by_position(app: &tauri::AppHandle, pos: u32) {
    let conns = app.state::<CfgState>().snapshot().connections;
    let Some(conn) = conns.get(pos as usize - 1) else {
        return;
    };
    let id = conn.id.clone();
    let _ = connect_by_id_internal(app, &id);
}

/// 移动接入：主窗口导航到 Settings → 移动接入（对应 Wails tray「移动接入…」）。
pub fn open_mobile_access(app: &tauri::AppHandle) {
    let Some(addr) = app.state::<ServerState>().addr() else {
        return;
    };
    let cfg = app.state::<CfgState>().snapshot();
    let url = windows::with_hotkey_hash(&format!("http://{addr}/settings?tab=mobile-access"), &cfg);
    if let Some(win) = app.get_webview_window("main") {
        if let Ok(u) = url::Url::parse(&url) {
            let _ = win.navigate(u);
        }
        reveal_window(app, &win);
    }
}

pub fn open_runners(app: &tauri::AppHandle) {
    if let Some(win) = app.get_webview_window("runners") {
        reveal_window(app, &win);
        return;
    }
    let lang = app.state::<AppMeta>().lang.clone();
    spawn_aux_window(app, move |a| windows::create_runners_window(a, &lang));
}

pub fn focus_connection(app: &tauri::AppHandle, key: &str) {
    let label = config::window_label_for_key(key);
    if let Some(win) = app.get_webview_window(&label) {
        reveal_window(app, &win);
    }
}

pub fn close_connection(app: &tauri::AppHandle, key: &str) {
    let label = config::window_label_for_key(key);
    if let Some(win) = app.get_webview_window(&label) {
        let _ = win.close();
    }
    app.state::<ConnState>().remove(key);
    crate::tray::rebuild_tray(app);
}

/// 重启自产 server：停止监听 → 关旧 → spawn 新 → 主窗口导航 → 重建托盘。
pub fn restart_server(app: &tauri::AppHandle) -> Result<(), String> {
    {
        let st = app.state::<ServerState>();
        let mut s = st.lock();
        if s.shutting_down || s.restarting || s.handle.is_none() || s.reused {
            return Ok(());
        }
        s.restarting = true;
    }
    let data_dir = app.state::<AppMeta>().data_dir.clone();
    let handle = {
        let st = app.state::<ServerState>();
        let s = st.lock();
        s.handle.clone()
    };
    if let Some(h) = handle {
        server::shutdown(&h);
    }
    let new_h = match server::spawn(&data_dir) {
        Ok(h) => h,
        Err(e) => {
            {
                let st = app.state::<ServerState>();
                st.lock().restarting = false;
            }
            return Err(e);
        }
    };
    {
        let st = app.state::<ServerState>();
        let mut s = st.lock();
        s.handle = Some(std::sync::Arc::new(new_h));
        s.addr = Some(s.handle.as_ref().unwrap().addr.clone());
        s.restarting = false;
    }
    navigate_main_to_server(app);
    crate::tray::rebuild_tray(app);
    Ok(())
}

/// 主窗口导航到本地 server（带快捷键 hash）。
pub fn navigate_main_to_server(app: &tauri::AppHandle) {
    let Some(addr) = app.state::<ServerState>().addr() else {
        crate::boot_log("navigate: no addr set, skipping");
        return;
    };
    let cfg = app.state::<CfgState>().snapshot();
    let url = windows::with_hotkey_hash(&format!("http://{addr}/"), &cfg);
    crate::boot_log(format!("navigate: target url = {url}"));
    match app.get_webview_window("main") {
        Some(win) => match url::Url::parse(&url) {
            Ok(u) => match win.navigate(u) {
                Ok(_) => crate::boot_log("navigate: win.navigate Ok"),
                Err(e) => crate::boot_log(format!("navigate: win.navigate ERR {e}")),
            },
            Err(e) => crate::boot_log(format!("navigate: url parse ERR {e}")),
        },
        None => crate::boot_log("navigate: get_webview_window('main') = None"),
    }
}
