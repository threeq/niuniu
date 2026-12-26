//! 窗口创建/管理：主窗口、picker、runners、远端连接窗口，以及关闭→托盘、
//! 加载过渡页（data: URL，与 Wails 版同款）、快捷键 hash 注入。

use base64::Engine;
use tauri::{Manager, WebviewUrl, WebviewWindow, WebviewWindowBuilder, WindowEvent};
use url::Url;

use crate::config::DesktopConfig;
use crate::i18n;
use crate::state::{ConnInfo, RebuildingState};

/// 每个 webview 创建链都必须带上 `.html5_drag_drop()`（关闭 Tauri 的原生拖放
/// 拦截，让网页拿回标准 HTML5 拖放）与 `.open_new_windows_externally()`
/// （new-window 请求交给系统浏览器）。
///
/// Tauri 2 默认开启原生拖放（`drag_drop_handler_enabled = true`）：Windows 上
/// tauri-runtime-wry 会调用 `with_drag_drop_handler`，wry 随即为窗口挂一个原生
/// OLE drop target（wry 的 webview2/drag_drop.rs → DragDropController），顶掉
/// WebView2 自带的 HTML5 拖放 —— 网页根本收不到 drag/drop 事件。这就是「桌面端
/// 把文件拖进工作空间 chat-input 毫无反应、而粘贴正常」的原因：粘贴走剪贴板，
/// 不经过拖放通道。Tauri 对此的原话是 "This is required to use HTML5 drag and
/// drop APIs on the frontend on Windows"。
///
/// 应用没有任何代码消费 Tauri 的原生拖放事件（tauri://drag-drop），所以关掉拦截
/// 不丢任何能力：前端沿用标准 HTML5 拖放（与浏览器同一套代码），拖拽上传恢复。
/// 未命中落点的文件拖放由前端 `installFileDropGuard` 兜底，不会触发 WebView2
/// 默认的「导航到该文件」。
///
/// 用 trait 而非裸调用：策略有名可 grep（新增窗口漏带时一查即知），说明只此一处。
pub trait Html5DragDrop: Sized {
    fn html5_drag_drop(self) -> Self;
    /// new-window 请求（window.open / target=_blank）→ 系统默认浏览器打开，
    /// 并拒绝在应用内新建 webview。
    ///
    /// Tauri/wry 默认把 new-window 请求静默丢弃：SPA 在 webview 里点 URL 走到
    /// `window.open(url, '_blank')` 时（团队/托管模式下 shell 端点不可用时的
    /// 标准路径）什么都不会发生——「桌面端 chat-flow 点击 URL 没有反应」的根因。
    /// 这里统一接管：http/https 交给系统浏览器（opener 插件），其余 scheme
    /// 直接拒绝；无论哪种都不在应用内开新窗。
    fn open_new_windows_externally(self) -> Self;
}

impl<'a> Html5DragDrop for WebviewWindowBuilder<'a, tauri::Wry, tauri::AppHandle> {
    fn html5_drag_drop(self) -> Self {
        self.disable_drag_drop_handler()
    }

    fn open_new_windows_externally(self) -> Self {
        self.on_new_window(|url, _features| {
            if matches!(url.scheme(), "http" | "https") {
                if let Err(e) = tauri_plugin_opener::open_url(url.as_str(), None::<&str>) {
                    eprintln!("open external url {:?} failed: {e}", url.as_str());
                }
            }
            tauri::webview::NewWindowResponse::Deny
        })
    }
}

/// WebView2 用户数据目录：固定到 ~/.niuniu/webview2（绝对路径，跨构建稳定，
/// 对齐 v1 main.go 的 WebviewUserDataPath）。避免启动上下文未继承 LOCALAPPDATA
/// 时 Tauri 解析失败、wry 回退到 CWD 下 <exename>.WebView2。
fn webview_data_dir() -> std::path::PathBuf {
    let p = crate::config::data_dir().join("webview2");
    let _ = std::fs::create_dir_all(&p);
    p
}

/// RGBA 窗口底色：WebView2 默认白底，webview 首帧渲染前会白屏一闪。设成各页面
/// 自身背景色（splash #111111 / picker #0a0a0a / runners #0b1220），窗口出现
/// 到首帧之间无感。
const SPLASH_BG: tauri::utils::config::Color = tauri::utils::config::Color(0x11, 0x11, 0x11, 0xFF);
const PICKER_BG: tauri::utils::config::Color = tauri::utils::config::Color(0x0A, 0x0A, 0x0A, 0xFF);
const RUNNERS_BG: tauri::utils::config::Color = tauri::utils::config::Color(0x0B, 0x12, 0x20, 0xFF);

/// 应用图标（512x512 appicon.png，编译期内嵌）。供全部窗口标题栏/任务栏与系统
/// 托盘使用，高分辨率源对齐 v1（Wails 的 app 级 Icon 对所有窗口生效），避免
/// default_window_icon（icons/icon.ico 仅 32x32）在高 DPI 下渲染模糊。
pub fn app_icon() -> tauri::image::Image<'static> {
    tauri::image::Image::from_bytes(include_bytes!("../assets/appicon.png"))
        .expect("embedded assets/appicon.png must be a valid PNG")
}

/// Windows：取 hwnd 所在显示器的真实工作区（rcWork，天然排除任务栏，无论其
/// 高度/位置/多屏布局）。失败返回 None，由调用方回退「显示器矩形 - 48 逻辑高」。
#[cfg(windows)]
fn workarea_of(win: &WebviewWindow) -> Option<(tauri::PhysicalPosition<i32>, tauri::PhysicalSize<u32>)> {
    use windows::Win32::Foundation::HWND;
    use windows::Win32::Graphics::Gdi::{
        GetMonitorInfoW, MonitorFromWindow, MONITORINFO, MONITOR_DEFAULTTONEAREST,
    };
    // tauri 的 hwnd() 返回其依赖版本 windows crate 的 HWND，.0 跨版本搬运裸句柄。
    let hwnd_raw = win.hwnd().ok()?.0;
    unsafe {
        let mon = MonitorFromWindow(HWND(hwnd_raw), MONITOR_DEFAULTTONEAREST);
        let mut info = MONITORINFO {
            cbSize: std::mem::size_of::<MONITORINFO>() as u32,
            ..Default::default()
        };
        if GetMonitorInfoW(mon, &mut info).as_bool() {
            let wa = info.rcWork;
            return Some((
                tauri::PhysicalPosition::new(wa.left, wa.top),
                tauri::PhysicalSize::new((wa.right - wa.left) as u32, (wa.bottom - wa.top) as u32),
            ));
        }
    }
    None
}

#[cfg(not(windows))]
fn workarea_of(
    _win: &WebviewWindow,
) -> Option<(tauri::PhysicalPosition<i32>, tauri::PhysicalSize<u32>)> {
    None
}

/// 各平台工作区不可用区预留（逻辑 px，仅在没有实测工作区时生效——目前即
/// 非 Windows 全部路径）。保守取值：宁可用得少，不可压上系统栏。
#[cfg(target_os = "macos")]
const RESERVE_TOP_L: f64 = 25.0; // 常驻系统菜单栏
#[cfg(target_os = "macos")]
const RESERVE_BOTTOM_L: f64 = 70.0; // Dock（自动隐藏时略保守）
#[cfg(target_os = "linux")]
const RESERVE_TOP_L: f64 = 0.0; // 面板位置不定，仅底部保守预留
#[cfg(target_os = "linux")]
const RESERVE_BOTTOM_L: f64 = 48.0;
#[cfg(target_os = "windows")]
const RESERVE_TOP_L: f64 = 0.0; // 走 rcWork 实测，预留不参与
#[cfg(target_os = "windows")]
const RESERVE_BOTTOM_L: f64 = 0.0;

/// 把窗口尺寸/位置夹到所在显示器的真实工作区内。builder 的固定 inner_size 是
/// 逻辑像素：DPI 缩放（125%/150%）下 900/840/800 逻辑高会超过屏幕的可用逻辑
/// 高度（1080p@150% 仅 720），首次打开即表现为窗口下沿压进任务栏。
///
/// 三个关键点（2026-09-15 二次修正——v1 版窗口底仍压任务栏一个标题栏高度）：
/// 1. 工作区用 GetMonitorInfoW 的 rcWork 实测值，不猜任务栏高度；
/// 2. inner_size/set_size 都是客户区尺寸，标题栏+边框（约 40 逻辑高/8 宽）
///    不在内，可用区必须先扣掉外框，否则底沿恰好压进任务栏；
/// 3. 收尾用 outer_position/outer_size 实测外框，越界部分一次性平移校正——
///    chrome 估算的残差在这里收敛。
fn clamp_to_monitor(win: &WebviewWindow) {
    let Ok(cur) = win.inner_size() else {
        return;
    };
    // 隐藏窗口可能还没有关联显示器，回退主显示器。
    let mon = win
        .current_monitor()
        .ok()
        .flatten()
        .or_else(|| win.primary_monitor().ok().flatten());
    let Some(mon) = mon else {
        return;
    };
    let scale = mon.scale_factor();
    // 工作区（物理）：Windows 实测 rcWork；其它平台按平台预留常数收缩显示器
    // 矩形（macOS 顶部菜单栏+底部 Dock，Linux 底部面板）。
    let (wa_pos, wa_size) = workarea_of(win).unwrap_or_else(|| {
        let p = mon.position();
        let s = mon.size();
        let top_px = (RESERVE_TOP_L * scale).round() as u32;
        let bottom_px = (RESERVE_BOTTOM_L * scale).round() as u32;
        (
            tauri::PhysicalPosition::new(p.x, p.y + top_px as i32),
            tauri::PhysicalSize::new(
                s.width,
                s.height.saturating_sub(top_px + bottom_px),
            ),
        )
    });
    // 客户区可用逻辑尺寸 = 工作区物理 / 缩放 - 外框补偿。
    let avail_lw = ((wa_size.width as f64) / scale - 8.0).max(320.0);
    let avail_lh = ((wa_size.height as f64) / scale - 40.0).max(240.0);
    let lw = (cur.width as f64) / scale;
    let lh = (cur.height as f64) / scale;
    let new_lw = lw.min(avail_lw);
    let new_lh = lh.min(avail_lh);
    if new_lw != lw || new_lh != lh {
        let _ = win.set_size(tauri::LogicalSize::new(new_lw, new_lh));
    }
    // 在工作区内重居中（含外框的估算高度）。
    let x = wa_pos.x + ((wa_size.width as f64 - new_lw * scale) / 2.0).round() as i32;
    let y = wa_pos.y + ((wa_size.height as f64 - new_lh * scale) / 2.0).round() as i32;
    let _ = win.set_position(tauri::PhysicalPosition::new(x, y));
    // 实测收敛：外框越出工作区（上/下）就平移回来，chrome 估算残差在此归零。
    // Wayland 下客户端不允许定位（set_position 被 WM 忽略）、outer 坐标无全局
    // 意义，收敛无意义且可能算出垃圾平移——跳过，交给 WM 自行摆放。
    let on_wayland = cfg!(target_os = "linux")
        && std::env::var("WAYLAND_DISPLAY").map(|v| !v.is_empty()).unwrap_or(false);
    if !on_wayland {
        converge_into_workarea(win, wa_pos, wa_size);
    }
    crate::boot_log(format!(
        "clamp_to_monitor {}: inner {}x{} scale {:.2} workarea {}x{}@{},{} -> size {}x{} pos ({},{})",
        win.label(),
        cur.width,
        cur.height,
        scale,
        wa_size.width,
        wa_size.height,
        wa_pos.x,
        wa_pos.y,
        new_lw,
        new_lh,
        x,
        y
    ));
}

/// 实测收敛：读窗口真实外框位置/尺寸，越出工作区（上/下）的部分一次性平移
/// 校正——chrome 估算的残差在这里归零。
fn converge_into_workarea(
    win: &WebviewWindow,
    wa_pos: tauri::PhysicalPosition<i32>,
    wa_size: tauri::PhysicalSize<u32>,
) {
    let (Ok(op), Ok(os)) = (win.outer_position(), win.outer_size()) else {
        return;
    };
    let wa_top = wa_pos.y;
    let wa_bottom = wa_pos.y + wa_size.height as i32;
    let top = op.y;
    let bottom = op.y + os.height as i32;
    let mut dy = 0;
    if bottom > wa_bottom {
        dy = wa_bottom - bottom;
    } else if top < wa_top {
        dy = wa_top - top;
    }
    if dy != 0 {
        let _ = win.set_position(tauri::PhysicalPosition::new(op.x, op.y + dy));
    }
}

/// 主窗口初始加载页：data URL 旋转加载页（服务就绪后 navigate 到本地 SPA）。
pub fn create_main_window(
    app: &tauri::AppHandle,
    lang: &str,
    hidden: bool,
) -> tauri::Result<WebviewWindow> {
    let title = i18n::local_title(lang);
    // 所有 build() 经 webview_gate 串行（并发创建会在 WebView2 重入泵里嵌套，
    // 挂死主线程——见 webview_gate.rs 模块注释）。
    let win = crate::webview_gate::gated_create(app, || {
        WebviewWindowBuilder::new(app, "main", WebviewUrl::External(splash_data_url(lang)))
            .html5_drag_drop()
            .open_new_windows_externally()
            .title(title)
            .inner_size(1440.0, 900.0)
            .min_inner_size(800.0, 600.0)
            .center()
            .visible(!hidden)
            .icon(app_icon())?
            .background_color(SPLASH_BG)
            .data_directory(webview_data_dir())
            .build()
    })?;
    clamp_to_monitor(&win);
    Ok(win)
}

/// picker（连接管理）窗口：内嵌 /index.html。
pub fn create_picker_window(app: &tauri::AppHandle, lang: &str) -> tauri::Result<WebviewWindow> {
    let win = crate::webview_gate::gated_create(app, || {
        WebviewWindowBuilder::new(app, "picker", WebviewUrl::App("index.html".into()))
            .html5_drag_drop()
            .open_new_windows_externally()
            .title(i18n::manage_title(lang))
            .inner_size(1280.0, 800.0)
            .visible(false)
            .icon(app_icon())?
            .background_color(PICKER_BG)
            .data_directory(webview_data_dir())
            .build()
    })?;
    clamp_to_monitor(&win);
    Ok(win)
}

/// 执行器管理窗口（占位页；执行器子系统 v2 尚未移植）。
pub fn create_runners_window(app: &tauri::AppHandle, lang: &str) -> tauri::Result<WebviewWindow> {
    let win = crate::webview_gate::gated_create(app, || {
        WebviewWindowBuilder::new(app, "runners", WebviewUrl::App("runners.html".into()))
            .html5_drag_drop()
            .open_new_windows_externally()
            .title(i18n::runners_title(lang))
            .inner_size(900.0, 640.0)
            .visible(false)
            .icon(app_icon())?
            .background_color(RUNNERS_BG)
            .data_directory(webview_data_dir())
            .build()
    })?;
    clamp_to_monitor(&win);
    Ok(win)
}

/// 远端连接窗口：加载 connecting 过渡页（页面自身轮询健康后跳转到目标）。
///
/// 新建 webview 窗口必须在独立线程：快捷键 handler 在主线程的 WM_HOTKEY
/// wndproc 里执行、托盘菜单在主线程事件回调里执行，主线程同步 build() 时
/// WebView2 的异步初始化需要消息泵，嵌在回调里会把整个事件循环挂死（表现为
/// Ctrl+Shift+数字「无效」）。线程内 build() 经事件循环 proxy 派发，主线程
/// 空闲时完成创建，show/focus 消息排队在其后按序执行。
pub fn open_connection_window(
    app: &tauri::AppHandle,
    lang: &str,
    key: &str,
    info: &ConnInfo,
) -> tauri::Result<()> {
    let label = crate::config::window_label_for_key(key);
    if let Some(win) = app.get_webview_window(&label) {
        // 已存在：恢复并聚焦（纯窗口操作，无 webview 创建，可同步）
        crate::commands::reveal_window(app, &win);
        return Ok(());
    }
    let app = app.clone();
    let lang = lang.to_string();
    let label = label.clone();
    let key = key.to_string();
    let info = info.clone();
    std::thread::spawn(move || {
        // 目标 URL 走 normalize_base_url：host 可能是完整 URL（scheme 进 URL），
        // 端口 0 表示 scheme 默认（443/80 省略），对应 v1 BuildURL。
        let base = crate::config::normalize_base_url(&info.host, info.port);
        let target = format!("{base}/");
        let url = connecting_splash_url(&lang, &info.name, &target);
        let built = crate::webview_gate::gated_create(&app, || {
            WebviewWindowBuilder::new(&app, &label, WebviewUrl::External(url))
                .html5_drag_drop()
                .open_new_windows_externally()
                .title(i18n::remote_title(&lang, &info.name, &base))
                .inner_size(1280.0, 840.0)
                .visible(false)
                .background_color(SPLASH_BG)
                .data_directory(webview_data_dir())
                .build()
        });
        match built {
            Ok(win) => {
                // 远程窗口 X 关闭 = 真关闭（与本地主窗口的 close->hide 不同）：
                // 清理 ConnState 并重建托盘，避免幽灵项（对应 v1 connwin.go
                // createAndRegisterConnWindow 的 WindowClosing 钩子）。
                register_conn_close_cleanup(&win, &app, &key);
                // 建后补挂高清图标（闭包返回 ()，builder 链上的 ? 传播不了）。
                // 图标/显隐/焦点统一经 dispatch_main：排队的主线程窗口任务可能
                // 落在另一创建的 WebView2 重入泵里被内联执行，同步 Win32 调用
                // 不得在泵内跑。
                let win2 = win.clone();
                let app2 = app.clone();
                crate::webview_gate::dispatch_main(&app, move || {
                    clamp_to_monitor(&win2);
                    let _ = win2.set_icon(app_icon());
                    crate::commands::reveal_window(&app2, &win2);
                });
            }
            // 连按两次快捷键的竞态：第二个线程撞已存在 label 报错，忽略即可。
            Err(e) => eprintln!("create connection window {label} failed: {e}"),
        }
    });
    Ok(())
}

/// 远程连接窗口关闭 → 从 ConnState 移除 + 重建托盘。不 prevent_close（远程窗口真关闭）。
fn register_conn_close_cleanup(window: &WebviewWindow, app: &tauri::AppHandle, key: &str) {
    let app = app.clone();
    let key = key.to_string();
    window.on_window_event(move |event| {
        if let WindowEvent::CloseRequested { .. } = event {
            if *app.state::<RebuildingState>().inner.lock().unwrap() {
                return; // 重建流程：放行真关闭，不在此清理
            }
            app.state::<crate::state::ConnState>().remove(&key);
            crate::tray::rebuild_tray(&app);
            // 不调用 api.prevent_close()：远程窗口允许真关闭
        }
    });
}

/// 为窗口注册「关闭 → 隐藏到托盘」行为。rebuilding 状态为 true 时放行真正关闭
/// （重建窗口流程用 destroy()，不受此 hook 影响）。
///
/// macOS 原生全屏窗口不能直接 hide()：窗口虽然不可见，但它所在的独立全屏
/// Space 不会退出，屏幕上会留下一个黑屏全屏页面（「没关干净」）。必须先退出
/// 全屏（toggleFullScreen），等退场动画真正结束（NSWindow styleMask 去掉
/// FullScreen 位）后再 hide。tao 的 set_fullscreen(false) 会立刻把内部状态置为
/// 非全屏，不能靠 is_fullscreen() 判断动画是否结束，所以这里直接查原生
/// styleMask；过渡期间在后台线程轮询，避免阻塞主线程动画。
pub fn register_close_to_tray(window: &WebviewWindow, app: &tauri::AppHandle) {
    let w = window.clone();
    let app = app.clone();
    window.on_window_event(move |event| {
        if let WindowEvent::CloseRequested { api, .. } = event {
            if *app.state::<RebuildingState>().inner.lock().unwrap() {
                return; // 重建流程：放行
            }
            api.prevent_close();
            hide_to_tray(&app, &w);
        }
    });
}

fn hide_to_tray(app: &tauri::AppHandle, w: &WebviewWindow) {
    #[cfg(target_os = "macos")]
    if mac_fullscreen_pending(w) {
        let _ = w.set_fullscreen(false);
        // 初始等待放在后台线程，确保不阻塞主线程上的全屏退场动画。
        schedule_hide_after_fullscreen_exit(app.clone(), w.clone(), 50);
        return;
    }
    #[cfg(not(target_os = "macos"))]
    let _ = app;
    let _ = w.hide();
}

/// macOS：窗口是否处于（或正在进入）原生全屏。除了 tao 的 is_fullscreen
/// （进入过渡期间仍为 true），还要查 NSWindow styleMask 的 FullScreen 位——
/// tao 在退出过渡一开始就把 is_fullscreen 置 false，但全屏 Space 要到动画结束
/// 才真正释放。必须在主线程调用。
#[cfg(target_os = "macos")]
fn mac_fullscreen_pending(w: &WebviewWindow) -> bool {
    use objc2_app_kit::{NSWindow, NSWindowStyleMask};
    if w.is_fullscreen().unwrap_or(false) {
        return true;
    }
    let Ok(ptr) = w.ns_window() else {
        return false;
    };
    if ptr.is_null() {
        return false;
    }
    // SAFETY: 窗口在回调期间存活，且此函数只在主线程调用。
    let ns_window: &NSWindow = unsafe { &*(ptr as *const NSWindow) };
    ns_window
        .styleMask()
        .contains(NSWindowStyleMask::FullScreen)
}

/// 后台等待约 80ms 后回到主线程检查；原生全屏退场完成再 hide，最多重试
/// `remaining` 次（50*80ms≈4s，超过则兜底 hide，避免永久不隐藏）。
#[cfg(target_os = "macos")]
fn schedule_hide_after_fullscreen_exit(
    app: tauri::AppHandle,
    w: WebviewWindow,
    remaining: u32,
) {
    std::thread::spawn(move || {
        std::thread::sleep(std::time::Duration::from_millis(80));
        let app2 = app.clone();
        let w2 = w.clone();
        let _ = app.run_on_main_thread(move || {
            if remaining > 0 && mac_fullscreen_pending(&w2) {
                schedule_hide_after_fullscreen_exit(app2, w2, remaining - 1);
            } else {
                let _ = w2.hide();
            }
        });
    });
}

/// 启动失败：主窗口内联显示错误页（对应 Wails showStartupError）。
pub fn show_startup_error(app: &tauri::AppHandle, err: &str) {
    let html = format!(
        "<html><body style='font-family:system-ui;padding:32px'><h1>无法启动 牛牛桌面版</h1><p>{}</p></body></html>",
        err.replace('&', "&amp;").replace('<', "&lt;").replace('>', "&gt;")
    );
    if let Some(win) = app.get_webview_window("main") {
        let url = data_url(&html);
        let _ = win.navigate(url);
        let _ = win.show();
    }
}

/// 主窗口切换全局快捷键组合的展示名（写入 config 用）。
/// 仅构造展示值，不在此注册（注册在 hotkeys.rs）。
pub fn hotkey_config_json(cfg: &DesktopConfig) -> serde_json::Value {
    serde_json::json!({
        "window": {
            "enabled": cfg.hotkey.toggle_window_enabled,
            "accelerator": if cfg.hotkey.toggle_window.trim().is_empty() {
                crate::config::default_window_accelerator()
            } else {
                cfg.hotkey.toggle_window.clone()
            },
        },
    })
}

/// 返回 "#__nnhk=<base64url json>"，供本地 SPA（server/web）同步读取快捷键配置。
pub fn hotkey_url_hash(cfg: &DesktopConfig) -> String {
    let raw = serde_json::to_string(&hotkey_config_json(cfg)).unwrap_or_else(|_| "{}".into());
    let b64 = base64::engine::general_purpose::URL_SAFE_NO_PAD.encode(raw.as_bytes());
    format!("#__nnhk={b64}")
}

/// 在 URL 上追加快捷键 hash（先剥离已有 fragment）。
pub fn with_hotkey_hash(url: &str, cfg: &DesktopConfig) -> String {
    let base = match url.find('#') {
        Some(i) => &url[..i],
        None => url,
    };
    format!("{base}{}", hotkey_url_hash(cfg))
}

/// 旋转加载页 data URL（主窗口）。body 做百分号编码，避免 url 解析致命。
fn splash_data_url(lang: &str) -> Url {
    let heading = i18n::local_boot_heading(lang);
    let sub = if lang == "zh" {
        "正在初始化本地服务"
    } else {
        "Initializing local service"
    };
    let body = format!(
        "<!doctype html><html><head><meta charset='utf-8'><title>Niuniu</title>\
         <style>body{{font-family:system-ui;display:flex;align-items:center;justify-content:center;height:100vh;margin:0;background:#111;color:#ccc}}\
         .s{{text-align:center}}h1{{font-weight:normal;margin:0 0 12px 0;font-size:24px}}p{{font-size:14px;color:#888}}\
         @keyframes spin{{to{{transform:rotate(360deg)}}}}\
         .spin{{width:32px;height:32px;border:3px solid #333;border-top-color:#0af;border-radius:50%;animation:spin 1s linear infinite;margin:0 auto 16px}}\
         </style></head><body><div class='s'><div class='spin'></div><h1>{heading}</h1><p>{sub}</p></div></body></html>"
    );
    data_url(&body)
}

/// 远端连接过渡页 data URL：轮询 /api/health 成功后跳转目标；到达上限强跳。
fn connecting_splash_url(lang: &str, name: &str, target: &str) -> Url {
    let connecting = if lang == "zh" {
        "正在连接"
    } else {
        "Connecting"
    };
    let brand = if lang == "zh" { "牛牛" } else { "Niuniu" };
    let t = target.replace('\\', "\\\\").replace('\'', "\\'");
    let n = name.replace('\\', "\\\\").replace('\'', "\\'");
    let body = format!(
        "<!doctype html><html><head><meta charset='utf-8'><title>{brand}</title>\
         <style>body{{font-family:system-ui;display:flex;align-items:center;justify-content:center;height:100vh;margin:0;background:#111;color:#ccc}}\
         .s{{text-align:center}}h1{{font-weight:normal;margin:0 0 12px 0;font-size:22px}}p{{font-size:14px;color:#888}}\
         @keyframes spin{{to{{transform:rotate(360deg)}}}}\
         .spin{{width:32px;height:32px;border:3px solid #333;border-top-color:#0af;border-radius:50%;animation:spin 1s linear infinite;margin:0 auto 16px}}\
         </style></head><body><div class='s'><div class='spin'></div><h1>{connecting} {n}…</h1><p>{t}</p></div>\
         <script>var T='{t}';var t0=Date.now(),gone=false,MIN=1200,CAP=15000;\
         function go(){{if(gone)return;gone=true;try{{location.replace(T)}}catch(e){{location.href=T}}}}\
         function probe(){{if(gone)return;fetch(T+'api/health',{{mode:'no-cors',cache:'no-store'}}).then(function(){{setTimeout(go,Math.max(0,MIN-(Date.now()-t0)))}}).catch(function(){{setTimeout(probe,700)}})}}\
         setTimeout(go,CAP);probe();</script></body></html>"
    );
    data_url(&body)
}

fn data_url(body: &str) -> Url {
    // 百分号编码，保留空格等（URL_SAFE_NO_PAD 不适合；用 form 编码空格为 +，再替换）
    let mut s = String::from("data:text/html;charset=utf-8,");
    for b in body.bytes() {
        match b {
            b'A'..=b'Z'
            | b'a'..=b'z'
            | b'0'..=b'9'
            | b'-'
            | b'_'
            | b'.'
            | b'~'
            | b'/'
            | b':'
            | b'&'
            | b'='
            | b','
            | b'('
            | b')'
            | b'+'
            | b' ' => {
                if b == b' ' {
                    s.push_str("%20");
                } else {
                    s.push(b as char);
                }
            }
            _ => {
                s.push('%');
                s.push_str(&format!("{b:02X}"));
            }
        }
    }
    Url::parse(&s).unwrap_or_else(|_| Url::parse("data:text/html,ok").unwrap())
}
