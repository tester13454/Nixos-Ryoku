use alarm_clock::*;
use serde_json::Value;
use std::sync::Arc;
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::net::UnixListener;
use tokio::sync::Mutex;

#[derive(Clone)]
struct State {
    cfg: Arc<Mutex<Config>>,
    ringing: Arc<Mutex<bool>>,
    /// Set only by Stop/Snooze. Nothing else may silence a ringing alarm.
    stop_requested: Arc<Mutex<bool>>,
    last_fired: Arc<Mutex<Option<i64>>>,
}

use clap::Parser;

#[derive(Parser)]
#[command(name = "alarmd")]
struct Args {
    #[arg(long)]
    now: bool,
    #[arg(long)]
    test: bool,
    #[arg(long)]
    list_sinks: bool,
}

#[tokio::main]
async fn main() {
    tracing_subscriber::fmt::init();
    let args = Args::parse();
    if args.list_sinks {
        for s in list_sinks() {
            println!("{}", s);
        }
        return;
    }
    if args.now || args.test {
        let state = State {
            cfg: Arc::new(Mutex::new(load_config())),
            ringing: Arc::new(Mutex::new(false)),
            stop_requested: Arc::new(Mutex::new(false)),
            last_fired: Arc::new(Mutex::new(None)),
        };
        // One-shot ring from the command line stays capped (--test 10s,
        // --now 60s): there is no GUI attached to stop it. Alarms fired by
        // the daemon are never capped.
        std::env::set_var("ALARM_DURATION", if args.test { "10" } else { "60" });
        *state.ringing.lock().await = true;
        ring_loop(state).await;
        return;
    }
    let _ = std::fs::remove_file(socket_path());
    let listener = UnixListener::bind(socket_path()).expect("bind socket");
    tracing::info!("alarmd listening on {:?}", socket_path());

    let state = State {
        cfg: Arc::new(Mutex::new(load_config())),
        ringing: Arc::new(Mutex::new(false)),
        stop_requested: Arc::new(Mutex::new(false)),
        last_fired: Arc::new(Mutex::new(None)),
    };

    let st = state.clone();
    tokio::spawn(async move {
        loop {
            tokio::time::sleep(tokio::time::Duration::from_secs(1)).await;
            let cfg = st.cfg.lock().await.clone();
            if !cfg.armed { continue; }
            if *st.ringing.lock().await { continue; }
            let now = chrono::Local::now();
            let (h, m) = (now.hour() as u8, now.minute() as u8);
            let weekday = now.weekday().num_days_from_sunday() as u8;
            let minute_key = now.timestamp() / 60;
            for a in &cfg.alarms {
                if !a.enabled { continue; }
                if a.hour != h || a.minute != m { continue; }
                if !a.days.is_empty() && !a.days.contains(&weekday) { continue; }
                {
                    let mut lf = st.last_fired.lock().await;
                    if *lf == Some(minute_key) { continue; }
                    *lf = Some(minute_key);
                }
                tracing::info!(
                    "alarm fired: {} ({}) at {:02}:{:02}",
                    a.label, a.id, a.hour, a.minute
                );
                let st2 = st.clone();
                tokio::spawn(async move { ring_supervised(st2).await; });
                break;
            }
        }
    });

    while let Ok((stream, _)) = listener.accept().await {
        let st = state.clone();
        tokio::spawn(async move {
            let (r, mut w) = stream.into_split();
            let mut reader = BufReader::new(r);
            let mut line = String::new();
            if reader.read_line(&mut line).await.is_ok() {
                let cmd: Result<Command, _> = serde_json::from_str(&line);
                let resp: Value = match cmd {
                    Ok(Command::Status) => {
                        let cfg = st.cfg.lock().await.clone();
                        let ringing = *st.ringing.lock().await;
                        serde_json::json!({"ok":true,"status":{"armed":cfg.armed,"ringing":ringing,"alarms":cfg.alarms}})
                    }
                    Ok(Command::Arm { armed }) => {
                        let mut cfg = st.cfg.lock().await;
                        cfg.armed = armed;
                        save_config(&cfg);
                        serde_json::json!({"ok":true})
                    }
                    Ok(Command::RingNow) => {
                        tracing::info!("RingNow requested over socket");
                        let st2 = st.clone();
                        tokio::spawn(async move { ring_supervised(st2).await; });
                        serde_json::json!({"ok":true})
                    }
                    Ok(Command::Stop) => {
                        tracing::info!("stop requested: ring silenced");
                        *st.stop_requested.lock().await = true;
                        *st.ringing.lock().await = false;
                        serde_json::json!({"ok":true})
                    }
                    Ok(Command::Snooze { minutes }) => {
                        *st.stop_requested.lock().await = true;
                        *st.ringing.lock().await = false;
                        let st2 = st.clone();
                        tokio::spawn(async move {
                            tokio::time::sleep(tokio::time::Duration::from_secs(minutes as u64 * 60)).await;
                            ring_supervised(st2).await;
                        });
                        serde_json::json!({"ok":true})
                    }
                    Ok(Command::AddAlarm { alarm }) => {
                        let mut cfg = st.cfg.lock().await;
                        cfg.alarms.retain(|a| a.id != alarm.id);
                        cfg.alarms.push(alarm);
                        save_config(&cfg);
                        serde_json::json!({"ok":true})
                    }
                    Ok(Command::UpdateAlarm { alarm }) => {
                        let mut cfg = st.cfg.lock().await;
                        if let Some(slot) = cfg.alarms.iter_mut().find(|a| a.id == alarm.id) {
                            *slot = alarm;
                        } else {
                            cfg.alarms.push(alarm);
                        }
                        save_config(&cfg);
                        serde_json::json!({"ok":true})
                    }
                    Ok(Command::SetEnabled { id, enabled }) => {
                        let mut cfg = st.cfg.lock().await;
                        if let Some(a) = cfg.alarms.iter_mut().find(|a| a.id == id) {
                            a.enabled = enabled;
                        }
                        save_config(&cfg);
                        serde_json::json!({"ok":true})
                    }
                    Ok(Command::RemoveAlarm { id }) => {
                        let mut cfg = st.cfg.lock().await;
                        cfg.alarms.retain(|a| a.id != id);
                        save_config(&cfg);
                        serde_json::json!({"ok":true})
                    }
                    Err(e) => serde_json::json!({"ok":false,"error":e.to_string()}),
                };
                let _ = w.write_all(format!("{}\n", resp).as_bytes()).await;
            }
        });
    }
}

/// How long the ring stays on one output before it moves to the next device.
const SWITCH_AFTER: std::time::Duration = std::time::Duration::from_secs(300);

/// Ring until the alarm is stopped by hand. A ring started here cannot end on
/// its own: `ring_loop` only leaves on a Stop/Snooze, and if it ever returns
/// for any other reason the supervisor starts it again. The one and only way
/// an alarm goes quiet is a Stop/Snooze command.
async fn ring_supervised(state: State) {
    {
        let mut ringing = state.ringing.lock().await;
        if *ringing { return; }
        *ringing = true;
    }
    *state.stop_requested.lock().await = false;
    loop {
        ring_loop(state.clone()).await;
        if *state.stop_requested.lock().await { break; }
        tokio::time::sleep(tokio::time::Duration::from_secs(1)).await;
    }
    *state.ringing.lock().await = false;
}

async fn ring_loop(state: State) {
    max_all_volumes();
    let mut sinks = list_sinks();
    if sinks.is_empty() { sinks.push("@DEFAULT_SINK@".into()); }
    // Only the one-shot --now/--test paths pass ALARM_DURATION; a real alarm
    // runs with no cap at all.
    let cap: Option<std::time::Duration> = std::env::var("ALARM_DURATION")
        .ok()
        .and_then(|s| s.parse().ok())
        .map(std::time::Duration::from_secs);
    let switch_after: std::time::Duration = std::env::var("ALARM_ROTATE_SECS")
        .ok()
        .and_then(|s| s.parse().ok())
        .map(std::time::Duration::from_secs)
        .unwrap_or(SWITCH_AFTER);
    let start = std::time::Instant::now();
    let mut last_switch = start;
    let mut si = 0usize;
    let mut cycle = 0usize;
    loop {
        if *state.stop_requested.lock().await { break; }
        if let Some(cap) = cap {
            if start.elapsed() >= cap {
                *state.stop_requested.lock().await = true;
                break;
            }
        }
        if last_switch.elapsed() >= switch_after {
            si += 1;
            last_switch = std::time::Instant::now();
            // Whatever was touched in the meantime, every output goes back to
            // max before the ring continues on the next device.
            max_all_volumes();
        }
        let sink = sinks[si % sinks.len()].clone();
        set_default_sink(&sink);
        set_sink_volume(&sink, 200);
        unmute_sink(&sink);
        let freqs = [880.0f32, 1320.0, 1760.0];
        for f in freqs {
            if *state.stop_requested.lock().await { break; }
            let vol = (0.3 + (cycle as f32 * 0.05)).min(1.0);
            let _ = tokio::task::spawn_blocking(move || {
                play_tone(f, 0.4, vol);
            }).await;
        }
        if cycle > 2 {
            let _ = tokio::task::spawn_blocking(|| play_tone(440.0, 0.8, 0.8)).await;
        }
        tokio::time::sleep(std::time::Duration::from_secs(1)).await;
        cycle += 1;
    }
}

use chrono::{Datelike, Timelike};