use serde::{Deserialize, Serialize};
use std::path::PathBuf;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Alarm {
    pub id: String,
    pub label: String,
    pub hour: u8,
    pub minute: u8,
    pub days: Vec<u8>,
    pub enabled: bool,
    pub profile: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Config {
    pub alarms: Vec<Alarm>,
    pub armed: bool,
}

impl Default for Config {
    fn default() -> Self {
        Self { alarms: vec![], armed: false }
    }
}

pub fn config_path() -> PathBuf {
    let base = dirs::config_dir().unwrap_or_else(|| PathBuf::from("/tmp"));
    base.join("alarm-clock").join("config.toml")
}

pub fn state_dir() -> PathBuf {
    let base = dirs::state_dir().unwrap_or_else(|| PathBuf::from("/tmp"));
    base.join("alarm-clock")
}

pub fn socket_path() -> PathBuf {
    let base = std::env::var("XDG_RUNTIME_DIR").unwrap_or_else(|_| "/tmp".into());
    PathBuf::from(base).join("alarm-clock.sock")
}

#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(tag = "cmd")]
pub enum Command {
    Status,
    Arm { armed: bool },
    RingNow,
    Stop,
    AddAlarm { alarm: Alarm },
    UpdateAlarm { alarm: Alarm },
    RemoveAlarm { id: String },
    SetEnabled { id: String, enabled: bool },
    Snooze { minutes: u32 },
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Status {
    pub armed: bool,
    pub ringing: bool,
    pub current_sink: Option<String>,
    pub alarms: Vec<Alarm>,
}

pub fn load_config() -> Config {
    let p = config_path();
    if let Ok(s) = std::fs::read_to_string(&p) {
        toml::from_str(&s).unwrap_or_default()
    } else {
        Config::default()
    }
}

pub fn save_config(cfg: &Config) {
    let p = config_path();
    if let Some(parent) = p.parent() {
        let _ = std::fs::create_dir_all(parent);
    }
    if let Ok(s) = toml::to_string_pretty(cfg) {
        let _ = std::fs::write(&p, s);
    }
}

pub fn list_sinks() -> Vec<String> {
    let out = std::process::Command::new("pactl")
        .args(["list", "sinks", "short"])
        .output();
    match out {
        Ok(o) => String::from_utf8_lossy(&o.stdout)
            .lines()
            .filter_map(|l| l.split_whitespace().nth(1).map(|s| s.to_string()))
            .collect(),
        Err(_) => vec![],
    }
}

pub fn set_default_sink(name: &str) {
    let _ = std::process::Command::new("pactl")
        .args(["set-default-sink", name])
        .status();
}

pub fn set_sink_volume(name: &str, pct: u32) {
    let _ = std::process::Command::new("pactl")
        .args(["set-sink-volume", name, &format!("{}%", pct)])
        .status();
}

pub fn unmute_sink(name: &str) {
    let _ = std::process::Command::new("pactl")
        .args(["set-sink-mute", name, "0"])
        .status();
}

pub fn sink_alsa_card(sink: &str) -> Option<String> {
    // Parse `pactl list sinks` for the named sink's alsa.card property.
    let out = std::process::Command::new("pactl")
        .args(["list", "sinks"])
        .output()
        .ok()?;
    let text = String::from_utf8_lossy(&out.stdout);
    let mut current_name: Option<String> = None;
    for line in text.lines() {
        let t = line.trim();
        if t.starts_with("Name:") {
            current_name = t.split_whitespace().nth(1).map(|s| s.to_string());
        }
        if t.starts_with("alsa.card =") {
            if current_name.as_deref() == Some(sink) {
                // alsa.card = "4"
                let card = t.split('=').nth(1)?.trim().trim_matches('"').to_string();
                return Some(card);
            }
        }
    }
    None
}

pub fn max_all_volumes() {
    for s in list_sinks() {
        set_sink_volume(&s, 200);
        unmute_sink(&s);
        // Hardware gain stage: derive the card from the sink's own alsa.card
        // and open every playback mixer on it to 100%. The full control list
        // is enumerated rather than a fixed Master/PCM/Headphone/Front list:
        // cards differ (the analog output here is card 3 with Master, PCM,
        // Headphone, Front, Surround, Center, LFE, Line, Beep, IEC958*), and
        // the older fixed list silently skipped whatever the card named
        // differently. Capture controls are skipped on purpose — they carry
        // no playback volume and maxing them would blow the microphone gain.
        if let Some(card) = sink_alsa_card(&s) {
            for ctl in playback_controls(&card) {
                let _ = std::process::Command::new("amixer")
                    .args(["-c", card.as_str(), "-q", "set", ctl.as_str(), "100%", "unmute"])
                    .stderr(std::process::Stdio::null())
                    .status();
            }
        }
    }
}

/// Names of the playback-capable simple mixer controls on an ALSA card.
/// `amixer sget` lists `pvolume` in the capabilities of playback controls and
/// `cvolume` for capture controls, which is what separates the two.
fn playback_controls(card: &str) -> Vec<String> {
    let Ok(out) = std::process::Command::new("amixer")
        .args(["-c", card, "scontrols"])
        .output()
    else {
        return Vec::new();
    };
    let text = String::from_utf8_lossy(&out.stdout);
    let mut controls = Vec::new();
    for line in text.lines() {
        // Simple mixer control 'Master',0
        let Some(name) = line.split('\'').nth(1) else { continue };
        let Ok(caps) = std::process::Command::new("amixer")
            .args(["-c", card, "sget", name])
            .output()
        else {
            continue;
        };
        if String::from_utf8_lossy(&caps.stdout).contains("pvolume") {
            controls.push(name.to_string());
        }
    }
    controls
}

pub fn play_tone(freq: f32, dur_secs: f32, volume: f32) {
    use rodio::{OutputStream, Sink, Source, source::SineWave};
    use std::time::Duration;
    if let Ok((stream, handle)) = OutputStream::try_default() {
        let sink = Sink::try_new(&handle).ok();
        if let Some(sink) = sink {
            let source = SineWave::new(freq)
                .take_duration(Duration::from_secs_f32(dur_secs))
                .amplify(volume);
            sink.append(source);
            sink.sleep_until_end();
        }
        drop(stream);
    }
}