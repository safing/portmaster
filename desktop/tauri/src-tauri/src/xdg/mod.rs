use cached::proc_macro::once;
use dataurl::DataUrl;
use gdk_pixbuf::{Pixbuf, PixbufError};
use gtk_sys::{
    gtk_icon_info_free, gtk_icon_info_get_filename, gtk_icon_theme_get_default,
    gtk_icon_theme_lookup_icon,
};
use log::{debug, error};
use std::collections::HashMap;
use std::ffi::{c_char, c_int};
use std::ffi::{CStr, CString};
use std::io;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, RwLock};
use std::time::{Duration, Instant};
use std::{
    env, fs,
    io::{Error, ErrorKind},
};
use thiserror::Error;

use ini::{Ini, ParseOption};

#[derive(Clone, Debug, PartialEq, Eq, Hash)]
struct ProcessCacheKey {
    exec_path: String,
    cmdline: String,
    matching_path: String,
}

impl From<&ProcessInfo> for ProcessCacheKey {
    fn from(info: &ProcessInfo) -> Self {
        Self {
            exec_path: info.exec_path.clone(),
            cmdline: info.cmdline.clone(),
            matching_path: info.matching_path.clone(),
        }
    }
}

#[derive(Clone, Debug)]
struct ParsedDesktopEntry {
    name_lower: Option<String>,
    exec_lower: Option<String>,
    info: AppInfo,
}

const NEGATIVE_CACHE_TTL: Duration = Duration::from_secs(300);

enum CachedAppInfo {
    Found(AppInfo),
    NotFound(Instant),
}

lazy_static! {
    static ref APP_INFO_CACHE: Arc<RwLock<HashMap<ProcessCacheKey, CachedAppInfo>>> =
        Arc::new(RwLock::new(HashMap::new()));
    // Serialize GTK icon-theme FFI calls (e.g. during parallel unit tests);
    // production callers also dispatch onto the GTK main thread via glib::idle_add.
    static ref GTK_ICON_LOOKUP_LOCK: Mutex<()> = Mutex::new(());
}

#[derive(Debug, Error)]
pub enum LookupError {
    #[error(transparent)]
    IoError(#[from] std::io::Error),
}

pub type Result<T> = std::result::Result<T, LookupError>;

#[derive(Clone, Debug, serde::Serialize)]
pub struct AppInfo {
    pub icon_name: String,
    pub app_name: String,
    pub icon_dataurl: String,
    pub comment: String,
}

impl Default for AppInfo {
    fn default() -> Self {
        AppInfo {
            icon_dataurl: "".to_string(),
            icon_name: "".to_string(),
            app_name: "".to_string(),
            comment: "".to_string(),
        }
    }
}

#[derive(Clone, serde::Serialize, Debug)]
pub struct ProcessInfo {
    pub exec_path: String,
    pub cmdline: String,
    pub pid: i64,
    pub matching_path: String,
}

impl std::fmt::Display for ProcessInfo {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(
            f,
            "{} (cmdline={}) (pid={}) (matching_path={})",
            self.exec_path, self.cmdline, self.pid, self.matching_path
        )
    }
}

pub fn lookup_cached_app_info(process_info: &ProcessInfo) -> Option<Result<AppInfo>> {
    lookup_cached_app_info_at(process_info, Instant::now())
}

fn lookup_cached_app_info_at(process_info: &ProcessInfo, now: Instant) -> Option<Result<AppInfo>> {
    let cache_key = ProcessCacheKey::from(process_info);
    let cache = APP_INFO_CACHE.read().ok()?;
    match cache.get(&cache_key)? {
        CachedAppInfo::Found(info) => return Some(Ok(info.clone())),
        CachedAppInfo::NotFound(cached_at)
            if now.saturating_duration_since(*cached_at) < NEGATIVE_CACHE_TTL =>
        {
            return Some(Err(
                io::Error::new(io::ErrorKind::NotFound, "not found").into()
            ));
        }
        CachedAppInfo::NotFound(_) => {}
    }
    drop(cache);

    // Another lookup may have refreshed the entry since the read lock was released.
    let mut cache = APP_INFO_CACHE.write().ok()?;
    if matches!(cache.get(&cache_key), Some(CachedAppInfo::NotFound(cached_at))
        if now.saturating_duration_since(*cached_at) >= NEGATIVE_CACHE_TTL)
    {
        cache.remove(&cache_key);
    }
    None
}

pub fn match_app_info_candidates(process_info: &ProcessInfo) -> Result<Vec<AppInfo>> {
    let mut needles = Vec::new();
    if !process_info.exec_path.is_empty() {
        needles.push(process_info.exec_path.as_str())
    }
    if !process_info.cmdline.is_empty() {
        needles.push(process_info.cmdline.as_str())
    }
    if !process_info.matching_path.is_empty() {
        needles.push(process_info.matching_path.as_str())
    }

    // sort and deduplicate
    needles.sort();
    needles.dedup();

    if needles.is_empty() {
        cache_app_info(process_info, None);
        return Err(Error::new(ErrorKind::NotFound, "failed to find app info".to_string()).into());
    }

    debug!("Searching app info for {:?}", process_info);

    let desktop_entries = get_cached_desktop_entries()?;

    let mut matches = Vec::new();
    for needle in needles {
        debug!("Trying needle {} on exec path", needle);
        matches.extend(match_desktop_entries(needle, CheckType::Exec, &desktop_entries));
        matches.extend(match_desktop_entries(needle, CheckType::Name, &desktop_entries));
    }

    if matches.is_empty() {
        cache_app_info(process_info, None);
        Err(Error::new(ErrorKind::NotFound, "failed to find app info".to_string()).into())
    } else {
        // sort matches by length
        matches.sort_by_key(|a| a.1);
        Ok(matches.into_iter().map(|(info, _)| info).collect())
    }
}

pub fn resolve_icon_for_candidates(
    process_info: &ProcessInfo,
    candidates: Vec<AppInfo>,
) -> Result<AppInfo> {
    for mut info in candidates {
        if info.icon_name.is_empty() {
            continue;
        }
        match get_icon_as_png_dataurl(&info.icon_name, 32) {
            Ok(du) => {
                debug!(
                    "[xdg] best match for {:?} is {:?}",
                    process_info, info.icon_name
                );

                info.icon_dataurl = du.1;
                cache_app_info(process_info, Some(info.clone()));
                return Ok(info);
            }
            Err(err) => {
                debug!(
                    "[xdg] {}: failed to get icon: {}",
                    info.icon_name,
                    err
                );
            }
        }
    }

    cache_app_info(process_info, None);
    Err(Error::new(ErrorKind::NotFound, "failed to find app info".to_string()).into())
}

fn cache_app_info(process_info: &ProcessInfo, value: Option<AppInfo>) {
    if let Ok(mut cache) = APP_INFO_CACHE.write() {
        let value = match value {
            Some(info) => CachedAppInfo::Found(info),
            None => CachedAppInfo::NotFound(Instant::now()),
        };
        cache.insert(ProcessCacheKey::from(process_info), value);
    }
}

#[cfg(test)]
pub fn get_app_info(process_info: ProcessInfo) -> Result<AppInfo> {
    if let Some(cached) = lookup_cached_app_info(&process_info) {
        return cached;
    }

    let candidates = match_app_info_candidates(&process_info)?;
    resolve_icon_for_candidates(&process_info, candidates)
}

/// Returns a vector of application directories that are expected
/// to contain all .desktop files the current user has access to.
/// The result of this function is cached for 5 minutes as it's not expected
/// that application directories actually change.
#[once(time = 300, sync_writes = true, result = true)]
fn get_application_directories() -> Result<Vec<PathBuf>> {
    let xdg_home = match env::var_os("XDG_DATA_HOME") {
        Some(path) => PathBuf::from(path),
        None => {
            let home = dirs::home_dir()
                .ok_or(Error::new(ErrorKind::Other, "Failed to get home directory"))?;

            home.join(".local/share")
        }
    };

    let extra_application_dirs = match env::var_os("XDG_DATA_DIRS") {
        Some(paths) => env::split_paths(&paths).collect(),
        None => {
            // Fallback if XDG_DATA_DIRS is not set. If it's set, it normally already contains /usr/share and
            // /usr/local/share
            vec![
                PathBuf::from("/usr/share"),
                PathBuf::from("/usr/local/share"),
            ]
        }
    };

    let mut app_dirs = Vec::new();
    for extra_dir in extra_application_dirs {
        app_dirs.push(extra_dir.join("applications"));
    }

    app_dirs.push(xdg_home.join("applications"));

    Ok(app_dirs)
}

/// Parses and caches all `.desktop` entries across XDG application directories
/// for 5 minutes so repeated icon lookups do not re-read and re-parse hundreds
/// of `.desktop` files from disk on every request.
#[once(time = 300, sync_writes = true, result = true)]
fn get_cached_desktop_entries() -> Result<Vec<ParsedDesktopEntry>> {
    let mut entries = Vec::new();
    for dir in get_application_directories()? {
        let files = find_desktop_files(dir.as_path())?;
        entries.extend(parse_desktop_files(&files));
    }
    Ok(entries)
}

fn find_desktop_files(path: &Path) -> Result<Vec<fs::DirEntry>> {
    match path.read_dir() {
        Ok(files) => {
            let desktop_files = files
                .filter_map(|entry| entry.ok())
                .filter(|entry| match entry.file_type() {
                    Ok(ft) => ft.is_file() || ft.is_symlink(),
                    _ => false,
                })
                .filter(|entry| entry.file_name().to_string_lossy().ends_with(".desktop"))
                .collect::<Vec<_>>();

            Ok(desktop_files)
        }
        Err(err) => {
            // We ignore NotFound errors here because not all application
            // directories need to exist.
            if err.kind() == ErrorKind::NotFound {
                Ok(Vec::new())
            } else {
                Err(err.into())
            }
        }
    }
}

fn parse_desktop_files(desktop_files: &[fs::DirEntry]) -> Vec<ParsedDesktopEntry> {
    let mut entries = Vec::with_capacity(desktop_files.len());

    for file in desktop_files {
        let content = match Ini::load_from_file_opt(
            file.path(),
            ParseOption {
                enabled_escape: false,
                enabled_quote: true,
            },
        ) {
            Ok(ini) => ini,
            Err(err) => {
                debug!(
                    "[xdg] skipping unreadable/malformed desktop file {:?}: {}",
                    file.path(),
                    err
                );
                continue;
            }
        };

        let desktop_section = match content.section(Some("Desktop Entry")) {
            Some(section) => section,
            None => continue,
        };

        let info = parse_app_info(desktop_section);
        let name_lower = desktop_section.get("Name").map(|s| s.to_lowercase());
        let exec_lower = desktop_section.get("Exec").map(|s| s.to_lowercase());

        entries.push(ParsedDesktopEntry {
            name_lower,
            exec_lower,
            info,
        });
    }

    entries
}

enum CheckType {
    Name,
    Exec,
}

fn match_desktop_entries(
    needle: &str,
    check: CheckType,
    entries: &[ParsedDesktopEntry],
) -> Vec<(AppInfo, usize)> {
    let needle_lower = needle.to_lowercase();
    let path = PathBuf::from(needle);
    let file_name_lower = path
        .as_path()
        .file_name()
        .and_then(|s| s.to_str())
        .map(|s| s.to_lowercase());

    let mut result = Vec::new();

    for entry in entries {
        let matches = match check {
            CheckType::Name => match (&entry.name_lower, &file_name_lower) {
                (Some(name), Some(file_name)) if !file_name.is_empty() && name.contains(file_name) => {
                    file_name.len()
                }
                _ => 0,
            },
            CheckType::Exec => match &entry.exec_lower {
                Some(exec) => {
                    if !needle_lower.is_empty() && exec.contains(&needle_lower) {
                        needle_lower.len()
                    } else if let Some(file_name) = &file_name_lower {
                        if !file_name.is_empty() && exec.starts_with(file_name) {
                            file_name.len()
                        } else {
                            0
                        }
                    } else {
                        0
                    }
                }
                None => 0,
            },
        };

        if matches > 0 {
            result.push((entry.info.clone(), matches));
        }
    }

    result
}

#[cfg(test)]
fn try_get_app_info(
    needle: &str,
    check: CheckType,
    desktop_files: &[fs::DirEntry],
) -> Result<Vec<(AppInfo, usize)>> {
    let entries = parse_desktop_files(desktop_files);
    let result = match_desktop_entries(needle, check, &entries);
    if !result.is_empty() {
        Ok(result)
    } else {
        Err(Error::new(ErrorKind::NotFound, "no matching .desktop files found").into())
    }
}

fn parse_app_info(props: &ini::Properties) -> AppInfo {
    AppInfo {
        icon_dataurl: "".to_string(),
        app_name: props.get("Name").unwrap_or_default().to_string(),
        comment: props.get("Comment").unwrap_or_default().to_string(),
        icon_name: props.get("Icon").unwrap_or_default().to_string(),
    }
}

fn get_icon_as_png_dataurl(name: &str, size: i8) -> Result<(String, String)> {
    if name.is_empty() {
        return Err(Error::new(ErrorKind::NotFound, "empty icon name").into());
    }

    let _gtk_guard = GTK_ICON_LOOKUP_LOCK.lock().unwrap_or_else(|e| e.into_inner());

    // gtk_icon_theme_get_default() is lightweight - it returns a borrowed reference to GTK's singleton icon theme
    let theme = unsafe { gtk_icon_theme_get_default() };
    if theme.is_null() {
        return Err(Error::new(ErrorKind::Other, "GTK not initialized").into());
    }

    let mut icons = Vec::new();

    // push the name
    icons.push(name);

    // if we don't find the icon by it's name and it includes an extension,
    // drop the extension and try without.
    let name_without_ext;
    if let Some(ext) = PathBuf::from(name).extension().and_then(|e| e.to_str()) {
        let mut ext_dot = String::from(".");
        ext_dot.push_str(ext);

        name_without_ext = name.replace(ext_dot.as_str(), "");
        icons.push(name_without_ext.as_str());
    } else {
        name_without_ext = String::from(name);
    }

    // The xdg-desktop icon specification allows a fallback for icons that contains dashes.
    // i.e. the following lookup order is used:
    //      - network-wired-secure
    //      - network-wired
    //      - network
    //
    name_without_ext
        .split('-')
        .for_each(|part| icons.push(part));

    for icon_name in icons {
        if icon_name.is_empty() {
            continue;
        }
        debug!("trying to load icon {}", icon_name);

        let Ok(c_str) = CString::new(icon_name) else {
            continue;
        };

        unsafe {
            let icon_info = gtk_icon_theme_lookup_icon(
                theme,
                c_str.as_ptr() as *const c_char,
                size as c_int,
                0,
            );
            if icon_info.is_null() {
                debug!("failed to lookup icon {}", icon_name);
                continue;
            }

            let filename_ptr = gtk_icon_info_get_filename(icon_info);
            if filename_ptr.is_null() {
                gtk_icon_info_free(icon_info);
                continue;
            }

            let filename = match CStr::from_ptr(filename_ptr).to_str() {
                Ok(s) => s.to_string(),
                Err(_) => {
                    gtk_icon_info_free(icon_info);
                    continue;
                }
            };

            gtk_icon_info_free(icon_info);

            match read_and_convert_pixbuf(filename.clone()) {
                Ok(pb) => return Ok((filename, pb)),
                Err(err) => {
                    debug!("failed to load icon from {}: {}", filename, err);
                    continue;
                }
            }
        }
    }

    Err(Error::new(ErrorKind::NotFound, "failed to find icon").into())
}

/*
fn get_icon_as_file_2(ext: &str, size: i32) -> io::Result<(String, Vec<u8>)> {
    let result: String;
    let buf: Vec<u8>;

    unsafe {
        let filename = CString::new(ext).unwrap();
        let null: u8 = 0;
        let p_null = &null as *const u8;
        let nullsize: usize = 0;
        let mut res = 0;
        let p_res = &mut res as *mut i32;
        let p_res = gio_sys::g_content_type_guess(filename.as_ptr(), p_null, nullsize, p_res);
        let icon = gio_sys::g_content_type_get_icon(p_res);
        g_free(p_res as *mut c_void);
        if DEFAULT_THEME.is_none() {
            let theme = gtk_icon_theme_get_default();
            if theme.is_null() {
                println!("You have to initialize GTK!");
                return Err(io::Error::new(io::ErrorKind::Other, "You have to initialize GTK!"))
            }
            let theme = gtk_icon_theme_get_default();
            DEFAULT_THEME = Some(theme);
        }
        let icon_names = gio_sys::g_themed_icon_get_names(icon as *mut GThemedIcon) as *mut *const i8;
        let icon_info = gtk_icon_theme_choose_icon(DEFAULT_THEME.unwrap(), icon_names, size, GTK_ICON_LOOKUP_NO_SVG);
        let filename = gtk_icon_info_get_filename(icon_info);

        gtk_icon_info_free(icon_info);

        result = CStr::from_ptr(filename).to_str().unwrap().to_string();

        buf = match read_and_convert_pixbuf(result.clone()) {
            Ok(pb) => pb,
            Err(_) => Vec::new(),
        };

        g_object_unref(icon as *mut GObject);
    }

    Ok((result, buf))

}
*/

fn read_and_convert_pixbuf(result: String) -> std::result::Result<String, glib::Error> {
    let pixbuf = match Pixbuf::from_file(result.clone()) {
        Ok(data) => Ok(data),
        Err(err) => {
            error!("failed to load icon pixbuf: {}", err);

            Pixbuf::from_resource(result.clone().as_str())
        }
    };

    match pixbuf {
        Ok(data) => match data.save_to_bufferv("png", &[]) {
            Ok(data) => {
                let mut du = DataUrl::new();

                du.set_media_type(Some("image/png".to_string()));
                du.set_data(&data);

                Ok(du.to_string())
            }
            Err(err) => Err(glib::Error::new(
                PixbufError::Failed,
                err.to_string().as_str(),
            )),
        },
        Err(err) => Err(err),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use ctor::ctor;
    use log::warn;
    use which::which;

    // Use the ctor create to setup a global initializer before our tests are executed.
    #[ctor]
    fn init() {
        // we need to initialize GTK before running our tests.
        // This is only required when unit tests are executed as
        // GTK will otherwise be initialize by Tauri.

        gtk::init().expect("failed to initialize GTK for tests")
    }

    #[test]
    fn test_negative_cache_expires_and_allows_successful_retry() {
        let process_info = ProcessInfo {
            exec_path: "/nonexistent/portmaster-negative-cache-test".to_string(),
            cmdline: String::new(),
            matching_path: String::new(),
            pid: -1,
        };
        let cache_key = ProcessCacheKey::from(&process_info);
        cache_app_info(&process_info, None);
        let cached_at = match APP_INFO_CACHE.read().unwrap().get(&cache_key) {
            Some(CachedAppInfo::NotFound(cached_at)) => *cached_at,
            _ => panic!("expected a negative cache entry"),
        };
        let expires_at = cached_at + NEGATIVE_CACHE_TTL;

        let before_expiry =
            lookup_cached_app_info_at(&process_info, expires_at - Duration::from_nanos(1));
        assert!(matches!(before_expiry, Some(Err(LookupError::IoError(err)))
            if err.kind() == ErrorKind::NotFound));

        assert!(lookup_cached_app_info_at(&process_info, expires_at).is_none());
        assert!(!APP_INFO_CACHE.read().unwrap().contains_key(&cache_key));

        let info = AppInfo {
            app_name: "Recovered app".to_string(),
            ..AppInfo::default()
        };
        cache_app_info(&process_info, Some(info.clone()));
        let cached_info = lookup_cached_app_info_at(&process_info, expires_at)
            .expect("expected a cache hit after retrying")
            .expect("expected the successful result");
        assert_eq!(cached_info.app_name, info.app_name);
    }

    #[test]
    fn test_find_info_success() {
        // we expect at least one of the following binaries to be installed
        // on a linux system
        let test_binaries = vec![
            "vim",             // vim is mostly bundled with a .desktop file
            "blueman-manager", // blueman-manager is the default bluetooth manager on most DEs
            "nautilus",        // nautlis: file-manager on GNOME DE
            "thunar",          // thunar: file-manager on XFCE
            "dolphin",         // dolphin: file-manager on KDE
        ];

        let mut bin_found = false;

        for cmd in test_binaries {
            match which(cmd) {
                Ok(bin) => {
                    bin_found = true;

                    let bin = bin.to_string_lossy().to_string();

                    let result = get_app_info(ProcessInfo {
                        cmdline: cmd.to_string(),
                        exec_path: bin.clone(),
                        matching_path: bin.clone(),
                        pid: 0,
                    })
                    .unwrap_or_else(|_| panic!("expected to find app info for {} ({})", bin, cmd));
                    let empty_string = String::from("");

                    // just make sure all fields are populated
                    assert_ne!(result.app_name, empty_string);
                    assert_ne!(result.comment, empty_string);
                    assert_ne!(result.icon_name, empty_string);
                    assert_ne!(result.icon_dataurl, empty_string);
                }
                Err(_) => {
                    // binary not found
                    continue;
                }
            }
        }

        if !bin_found {
            warn!("test_find_info_success: no test binary found, test was skipped")
        }
    }

    #[test]
    fn test_repeated_unknown_lookups_are_fast() {
        // Warm up any initial desktop-entry cache.
        let _ = get_app_info(ProcessInfo {
            exec_path: "/nonexistent/portmaster-warmup".to_string(),
            cmdline: "/nonexistent/portmaster-warmup --flag".to_string(),
            matching_path: "/nonexistent/portmaster-warmup".to_string(),
            pid: -1,
        });

        let start = std::time::Instant::now();
        for i in 0..10 {
            let path = format!("/nonexistent/portmaster-unknown-{}", i);
            let res = get_app_info(ProcessInfo {
                exec_path: path.clone(),
                cmdline: format!("{} --arg={}", path, i),
                matching_path: path,
                pid: -1,
            });
            assert!(res.is_err());
        }
        let elapsed = start.elapsed();
        assert!(
            elapsed < std::time::Duration::from_millis(200),
            "10 unknown app lookups took {:?}; desktop files must be cached instead of re-parsed on every lookup",
            elapsed
        );
    }

    #[test]
    fn test_empty_exec_path_does_not_collide_in_cache() {
        // First lookup with empty exec_path that misses.
        let miss = get_app_info(ProcessInfo {
            exec_path: String::new(),
            cmdline: "/nonexistent/portmaster-empty-exec-miss".to_string(),
            matching_path: "/nonexistent/portmaster-empty-exec-miss".to_string(),
            pid: -1,
        });
        assert!(miss.is_err());

        // Subsequent lookup with empty exec_path for a real binary must still succeed.
        let test_binaries = ["vim", "blueman-manager", "nautilus", "thunar", "dolphin"];
        for cmd in test_binaries {
            if let Ok(bin) = which(cmd) {
                let bin = bin.to_string_lossy().to_string();
                let res = get_app_info(ProcessInfo {
                    exec_path: String::new(),
                    cmdline: cmd.to_string(),
                    matching_path: bin.clone(),
                    pid: -1,
                });
                assert!(
                    res.is_ok(),
                    "lookup with empty exec_path for {} ({}) failed due to cache key collision: {:?}",
                    cmd,
                    bin,
                    res.err()
                );
                return;
            }
        }
    }

    #[test]
    fn test_malformed_desktop_file_does_not_abort_lookup() {
        let tmp = std::env::temp_dir().join(format!(
            "portmaster-xdg-test-{}",
            uuid::Uuid::new_v4()
        ));
        fs::create_dir_all(&tmp).unwrap();

        // Malformed INI (unterminated section bracket) sorted before valid entry.
        fs::write(tmp.join("00-broken.desktop"), "[Desktop Entry\nName=Broken\n").unwrap();
        fs::write(
            tmp.join("99-valid.desktop"),
            "[Desktop Entry]\nName=PortmasterValid\nExec=/usr/local/bin/pm-valid-test-app %U\nIcon=utilities-terminal\n",
        )
        .unwrap();

        let files = find_desktop_files(tmp.as_path()).unwrap();
        let res = try_get_app_info(
            "/usr/local/bin/pm-valid-test-app",
            CheckType::Exec,
            &files,
        );
        let _ = fs::remove_dir_all(&tmp);

        let matches = res.expect("malformed .desktop file must not abort valid match");
        assert!(!matches.is_empty());
        assert_eq!(matches[0].0.app_name, "PortmasterValid");
    }

    #[test]
    fn test_invalid_icon_name_with_nul_does_not_panic() {
        let res = get_icon_as_png_dataurl("bad\0icon", 32);
        assert!(res.is_err());
    }
}
