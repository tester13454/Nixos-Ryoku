use alarm_clock::*;
use chrono::{Datelike, Timelike};
use iced::border::Border;
use iced::time::every;
use iced::widget::{button, column, container, row, scrollable, text, text_input};
use iced::{Alignment, Background, Color, Element, Length, Subscription, Task, Theme};
use std::time::Duration;

const MONO: &[u8] = include_bytes!("../../assets/JetBrainsMono-Regular.ttf");
const MONO_BOLD: &[u8] = include_bytes!("../../assets/JetBrainsMono-Bold.ttf");

#[derive(Debug, Clone, PartialEq)]
enum Screen {
    Dashboard,
    Editor,
}

#[derive(Debug, Clone)]
struct Draft {
    id: Option<String>,
    hour: u8,
    minute: u8,
    days: Vec<u8>,
    label: String,
    enabled: bool,
}

impl Draft {
    fn new() -> Self {
        let now = chrono::Local::now();
        // default to the next full hour
        let hour = ((now.hour() as u8) + 1) % 24;
        Self { id: None, hour, minute: 0, days: vec![], label: "Alarm".into(), enabled: true }
    }
    fn from_alarm(a: &Alarm) -> Self {
        Self {
            id: Some(a.id.clone()),
            hour: a.hour,
            minute: a.minute,
            days: a.days.clone(),
            label: a.label.clone(),
            enabled: a.enabled,
        }
    }
}

struct App {
    status_text: String,
    armed: bool,
    ringing: bool,
    online: bool,
    now: String,
    alarms: Vec<Alarm>,
    screen: Screen,
    draft: Draft,
    pending_delete: Option<String>,
}

impl Default for App {
    fn default() -> Self {
        Self {
            status_text: "connecting…".into(),
            armed: false,
            ringing: false,
            online: false,
            now: chrono::Local::now().format("%H:%M").to_string(),
            alarms: vec![],
            screen: Screen::Dashboard,
            draft: Draft::new(),
            pending_delete: None,
        }
    }
}

fn send_cmd(cmd: &str) -> String {
    use std::io::{BufRead, BufReader, Write};
    use std::os::unix::net::UnixStream;
    let path = socket_path();
    if let Ok(mut stream) = UnixStream::connect(&path) {
        let _ = writeln!(stream, "{}", cmd);
        let _ = stream.shutdown(std::net::Shutdown::Write);
        let mut reader = BufReader::new(stream);
        let mut line = String::new();
        let _ = reader.read_line(&mut line);
        line
    } else {
        "daemon not running".into()
    }
}

#[derive(Debug, Clone)]
enum Msg {
    Tick,
    Refresh,
    ArmToggled(bool),
    RingNow,
    Stop,
    Snooze,
    NewAlarm,
    EditAlarm(Alarm),
    RequestDelete(String),
    ConfirmDelete(String),
    CancelDelete,
    ToggleEnabled(String, bool),
    HourDelta(i32),
    MinuteDelta(i32),
    ToggleDay(u8),
    ToggleDraftEnabled,
    LabelChanged(String),
    Save,
    Cancel,
}

const BG: Color = Color::from_rgb(0.043, 0.043, 0.051);
const SURFACE: Color = Color::from_rgb(0.075, 0.075, 0.086);
const SURFACE2: Color = Color::from_rgb(0.11, 0.11, 0.125);
const BORDER: Color = Color::from_rgba(1.0, 1.0, 1.0, 0.08);
const TEXT: Color = Color::from_rgb(0.96, 0.96, 0.957);
const MUTED: Color = Color::from_rgb(0.557, 0.557, 0.576);
const ACCENT: Color = Color::from_rgb(1.0, 0.231, 0.188);
const ACCENT_PRESS: Color = Color::from_rgb(0.851, 0.173, 0.133);

fn mono() -> iced::Font {
    iced::Font { family: iced::font::Family::Name("JetBrains Mono"), ..Default::default() }
}
fn ui_font() -> iced::Font {
    iced::Font { family: iced::font::Family::Name("JetBrains Mono"), ..Default::default() }
}

fn dark_theme() -> Theme {
    Theme::custom(
        "alarm-dark",
        iced::theme::Palette {
            background: BG,
            text: TEXT,
            primary: ACCENT,
            success: ACCENT,
            danger: ACCENT,
            warning: ACCENT,
        },
    )
}

fn card_style(state: Color) -> impl Fn(&Theme) -> container::Style {
    move |_t| container::Style {
        background: Some(Background::Color(SURFACE)),
        border: Border { color: state, width: 1.0, radius: 24.0.into() },
        ..Default::default()
    }
}

fn row_style(_t: &Theme) -> container::Style {
    container::Style {
        background: Some(Background::Color(SURFACE2)),
        border: Border { color: BORDER, width: 1.0, radius: 14.0.into() },
        ..Default::default()
    }
}

fn accent_button_style(_t: &Theme, status: button::Status) -> button::Style {
    let bg = match status {
        button::Status::Pressed => ACCENT_PRESS,
        button::Status::Hovered => Color::from_rgb(1.0, 0.33, 0.29),
        _ => ACCENT,
    };
    button::Style {
        background: Some(Background::Color(bg)),
        text_color: Color::WHITE,
        border: Border { radius: 14.0.into(), ..Default::default() },
        ..Default::default()
    }
}

fn outline_button_style(_t: &Theme, status: button::Status) -> button::Style {
    let bg = match status {
        button::Status::Pressed => Color::from_rgba(1.0, 0.231, 0.188, 0.16),
        button::Status::Hovered => Color::from_rgba(1.0, 0.231, 0.188, 0.09),
        _ => Color::TRANSPARENT,
    };
    button::Style {
        background: Some(Background::Color(bg)),
        text_color: ACCENT,
        border: Border { color: ACCENT, width: 1.0, radius: 14.0.into() },
        ..Default::default()
    }
}

fn neutral_button_style(_t: &Theme, status: button::Status) -> button::Style {
    let bg = match status {
        button::Status::Pressed => Color::from_rgb(0.16, 0.16, 0.18),
        button::Status::Hovered => Color::from_rgb(0.13, 0.13, 0.15),
        _ => Color::from_rgb(0.105, 0.105, 0.118),
    };
    button::Style {
        background: Some(Background::Color(bg)),
        text_color: TEXT,
        border: Border { color: BORDER, width: 1.0, radius: 14.0.into() },
        ..Default::default()
    }
}

fn day_labels() -> [&'static str; 7] {
    ["Su", "Mo", "Tu", "We", "Th", "Fr", "Sa"]
}

fn days_text(days: &[u8]) -> String {
    if days.is_empty() {
        return "every day".into();
    }
    let labels = day_labels();
    let mut out = vec![];
    for d in days {
        if let Some(l) = labels.get(*d as usize) {
            out.push(l.to_string());
        }
    }
    out.join(" ")
}

impl App {
    fn update(&mut self, msg: Msg) -> Task<Msg> {
        match msg {
            Msg::Tick => {
                self.now = chrono::Local::now().format("%H:%M").to_string();
                Task::none()
            }
            Msg::Refresh => {
                let resp = send_cmd(r#"{"cmd":"Status"}"#);
                match serde_json::from_str::<serde_json::Value>(resp.trim()) {
                    Ok(v) if v.get("ok").and_then(|b| b.as_bool()) == Some(true) => {
                        let st = v.get("status");
                        self.armed = st.and_then(|s| s.get("armed")).and_then(|b| b.as_bool()).unwrap_or(false);
                        self.ringing = st.and_then(|s| s.get("ringing")).and_then(|b| b.as_bool()).unwrap_or(false);
                        self.online = true;
                        self.alarms = st
                            .and_then(|s| s.get("alarms"))
                            .and_then(|a| serde_json::from_value::<Vec<Alarm>>(a.clone()).ok())
                            .unwrap_or_default();
                        let n = self.alarms.len();
                        self.status_text = if n == 0 {
                            "online · no alarms scheduled".into()
                        } else {
                            format!("online · {} alarm{}", n, if n == 1 { "" } else { "s" })
                        };
                    }
                    _ => {
                        self.online = false;
                        self.status_text = "daemon offline — start alarmd".into();
                    }
                }
                Task::none()
            }
            Msg::ArmToggled(v) => {
                let _ = send_cmd(&format!(r#"{{"cmd":"Arm","armed":{}}}"#, v));
                self.armed = v;
                Task::perform(async { Msg::Refresh }, |m| m)
            }
            Msg::RingNow => {
                let _ = send_cmd(r#"{"cmd":"RingNow"}"#);
                Task::perform(async { Msg::Refresh }, |m| m)
            }
            Msg::Stop => {
                let _ = send_cmd(r#"{"cmd":"Stop"}"#);
                Task::perform(async { Msg::Refresh }, |m| m)
            }
            Msg::Snooze => {
                let _ = send_cmd(r#"{"cmd":"Snooze","minutes":9}"#);
                Task::perform(async { Msg::Refresh }, |m| m)
            }
            Msg::NewAlarm => {
                self.pending_delete = None;
                self.draft = Draft::new();
                self.screen = Screen::Editor;
                Task::none()
            }
            Msg::EditAlarm(a) => {
                self.pending_delete = None;
                self.draft = Draft::from_alarm(&a);
                self.screen = Screen::Editor;
                Task::none()
            }
            Msg::ToggleDraftEnabled => {
                self.draft.enabled = !self.draft.enabled;
                Task::none()
            }
            Msg::RequestDelete(id) => {
                self.pending_delete = Some(id);
                Task::none()
            }
            Msg::ConfirmDelete(id) => {
                let _ = send_cmd(&format!(r#"{{"cmd":"RemoveAlarm","id":"{}"}}"#, id));
                self.pending_delete = None;
                Task::perform(async { Msg::Refresh }, |m| m)
            }
            Msg::CancelDelete => {
                self.pending_delete = None;
                Task::none()
            }
            Msg::ToggleEnabled(id, enabled) => {
                let _ = send_cmd(&format!(r#"{{"cmd":"SetEnabled","id":"{}","enabled":{}}}"#, id, enabled));
                Task::perform(async { Msg::Refresh }, |m| m)
            }
            Msg::HourDelta(d) => {
                self.draft.hour = ((self.draft.hour as i32 + d).rem_euclid(24)) as u8;
                Task::none()
            }
            Msg::MinuteDelta(d) => {
                self.draft.minute = ((self.draft.minute as i32 + d).rem_euclid(60)) as u8;
                Task::none()
            }
            Msg::ToggleDay(d) => {
                if let Some(pos) = self.draft.days.iter().position(|x| *x == d) {
                    self.draft.days.remove(pos);
                } else {
                    self.draft.days.push(d);
                    self.draft.days.sort();
                }
                Task::none()
            }
            Msg::LabelChanged(s) => {
                self.draft.label = s;
                Task::none()
            }
            Msg::Save => {
                let id = self.draft.id.clone().unwrap_or_else(|| format!("a{}", chrono::Local::now().timestamp_millis()));
                let label = if self.draft.label.trim().is_empty() { "Alarm".to_string() } else { self.draft.label.trim().to_string() };
                let alarm = Alarm {
                    id: id.clone(),
                    label,
                    hour: self.draft.hour,
                    minute: self.draft.minute,
                    days: self.draft.days.clone(),
                    enabled: self.draft.enabled,
                    profile: "default".into(),
                };
                let payload = serde_json::json!({"cmd":"UpdateAlarm","alarm":alarm}).to_string();
                let _ = send_cmd(&payload);
                // Remember the saved id so this draft keeps editing that alarm
                // instead of adding a second copy if SAVE is hit again.
                self.draft.id = Some(id);
                self.screen = Screen::Dashboard;
                Task::perform(async { Msg::Refresh }, |m| m)
            }
            Msg::Cancel => {
                self.screen = Screen::Dashboard;
                Task::none()
            }
        }
    }

    fn subscription(&self) -> Subscription<Msg> {
        Subscription::batch([
            every(Duration::from_secs(1)).map(|_| Msg::Tick),
            every(Duration::from_secs(5)).map(|_| Msg::Refresh),
        ])
    }

    fn state_color(&self) -> Color {
        if self.ringing || self.armed { ACCENT } else { MUTED }
    }

    fn dashboard(&self) -> Element<'_, Msg> {
        let state_color = self.state_color();
        let (state_label, _) = if self.ringing {
            ("RINGING", ACCENT)
        } else if self.armed {
            ("ARMED", ACCENT)
        } else if self.online {
            ("DISARMED", MUTED)
        } else {
            ("OFFLINE", MUTED)
        };

        let clock = text(&self.now).size(104).font(mono()).style(|_| iced::widget::text::Style { color: Some(TEXT) });

        let dot = container(text(""))
            .width(Length::Fixed(10.0))
            .height(Length::Fixed(10.0))
            .style(move |_| container::Style {
                background: Some(Background::Color(state_color)),
                border: Border { radius: 5.0.into(), ..Default::default() },
                ..Default::default()
            });
        let state = text(state_label).size(13).font(ui_font()).style(move |_| iced::widget::text::Style { color: Some(state_color) });
        let state_row = row![dot, state].spacing(10).align_y(Alignment::Center);

        let actions: Element<Msg> = if self.ringing {
            row![
                button(text("STOP").size(17).font(ui_font()).align_x(Alignment::Center))
                    .on_press(Msg::Stop)
                    .style(accent_button_style)
                    .width(Length::Fixed(150.0))
                    .padding(15),
                button(text("SNOOZE 9").size(17).font(ui_font()).align_x(Alignment::Center))
                    .on_press(Msg::Snooze)
                    .style(neutral_button_style)
                    .width(Length::Fixed(150.0))
                    .padding(15),
            ]
            .spacing(12)
            .into()
        } else {
            row![
                button(text(if self.armed { "DISARM" } else { "ARM" }).size(17).font(ui_font()).align_x(Alignment::Center))
                    .on_press(Msg::ArmToggled(!self.armed))
                    .style(if self.armed { neutral_button_style } else { accent_button_style })
                    .width(Length::Fixed(150.0))
                    .padding(15),
                button(text("RING NOW").size(17).font(ui_font()).align_x(Alignment::Center))
                    .on_press(Msg::RingNow)
                    .style(outline_button_style)
                    .width(Length::Fixed(150.0))
                    .padding(15),
            ]
            .spacing(12)
            .into()
        };

        // alarm list
        let mut list_col = column![].spacing(8);
        for a in &self.alarms {
            let time = text(format!("{:02}:{:02}", a.hour, a.minute))
                .size(28)
                .font(mono())
                .style(|_| iced::widget::text::Style { color: Some(if a.enabled { TEXT } else { MUTED }) });
            let meta = text(format!("{} · {}", days_text(&a.days), a.label))
                .size(12)
                .font(ui_font())
                .style(|_| iced::widget::text::Style { color: Some(MUTED) });
            let toggle = button(
                text(if a.enabled { "ON" } else { "OFF" }).size(11).font(ui_font()).align_x(Alignment::Center),
            )
            .on_press(Msg::ToggleEnabled(a.id.clone(), !a.enabled))
            .style(if a.enabled { accent_button_style } else { neutral_button_style })
            .padding(8);
            let edit = button(text("EDIT").size(11).font(ui_font()))
                .on_press(Msg::EditAlarm(a.clone()))
                .style(neutral_button_style)
                .padding(8);
            let confirming = self.pending_delete.as_deref() == Some(a.id.as_str());
            let del: Element<Msg> = if confirming {
                row![
                    button(text("SURE?").size(11).font(ui_font()))
                        .on_press(Msg::ConfirmDelete(a.id.clone()))
                        .style(accent_button_style)
                        .padding(8),
                    button(text("NO").size(11).font(ui_font()))
                        .on_press(Msg::CancelDelete)
                        .style(neutral_button_style)
                        .padding(8),
                ]
                .spacing(4)
                .into()
            } else {
                button(text("DEL").size(11).font(ui_font()))
                    .on_press(Msg::RequestDelete(a.id.clone()))
                    .style(neutral_button_style)
                    .padding(8)
                    .into()
            };
            let info = column![time, meta].spacing(2);
            let right = row![toggle, edit, del].spacing(6);
            let spacer = container(text("")).width(Length::Fill);
            let r = row![info, spacer, right]
                .align_y(Alignment::Center)
                .padding(12);
            list_col = list_col.push(container(r).style(row_style));
        }

        let add_btn = button(text("+  ADD ALARM").size(13).font(ui_font()).align_x(Alignment::Center))
            .on_press(Msg::NewAlarm)
            .style(outline_button_style)
            .width(Length::Fill)
            .padding(12);

        let list: Element<Msg> = if self.alarms.is_empty() {
            container(
                text("No alarms yet — add one to get started.")
                    .size(12)
                    .font(ui_font())
                    .style(|_| iced::widget::text::Style { color: Some(MUTED) }),
            )
            .padding(12)
            .into()
        } else {
            scrollable(list_col).height(Length::Fixed(180.0)).into()
        };

        let footer = text(&self.status_text).size(11).font(ui_font()).style(|_| iced::widget::text::Style { color: Some(MUTED) });
        let refresh = button(text("refresh").size(11).font(ui_font()))
            .on_press(Msg::Refresh)
            .style(|_t, _s| button::Style { background: None, text_color: MUTED, ..Default::default() })
            .padding(2);

        let card = container(
            column![
                clock,
                state_row,
                actions,
                container(text(""))
                    .width(Length::Fill)
                    .height(Length::Fixed(1.0))
                    .style(|_| container::Style { background: Some(Background::Color(BORDER)), ..Default::default() }),
                list,
                add_btn,
                row![
                    footer,
                    container(text("")).width(Length::Fill),
                    refresh
                ]
                .align_y(Alignment::Center),
            ]
            .spacing(16)
            .align_x(Alignment::Center),
        )
        .style(card_style(self.state_color()))
        .padding(28)
        .width(Length::Fixed(460.0));

        container(card)
            .width(Length::Fill)
            .height(Length::Fill)
            .center_x(Length::Fill)
            .center_y(Length::Fill)
            .style(|_| container::Style { background: Some(Background::Color(BG)), ..Default::default() })
            .into()
    }

    fn editor(&self) -> Element<'_, Msg> {
        let time = text(format!("{:02}:{:02}", self.draft.hour, self.draft.minute))
            .size(80)
            .font(mono())
            .style(|_| iced::widget::text::Style { color: Some(TEXT) });

        let step = |m: Msg, glyph: &'static str, w: f32| -> Element<'_, Msg> {
            button(text(glyph).size(13).font(ui_font()).align_x(Alignment::Center))
                .on_press(m)
                .style(neutral_button_style)
                .width(Length::Fixed(w))
                .padding(9)
                .into()
        };

        let hour_col = column![
            step(Msg::HourDelta(1), "▲", 58.0),
            text("HR").size(10).font(ui_font()).style(|_| iced::widget::text::Style { color: Some(MUTED) }),
            step(Msg::HourDelta(-1), "▼", 58.0),
        ]
        .spacing(6)
        .align_x(Alignment::Center);

        let min_col = column![
            row![step(Msg::MinuteDelta(1), "+1", 38.0), step(Msg::MinuteDelta(5), "+5", 38.0)].spacing(6),
            text("MIN").size(10).font(ui_font()).style(|_| iced::widget::text::Style { color: Some(MUTED) }),
            row![step(Msg::MinuteDelta(-1), "−1", 38.0), step(Msg::MinuteDelta(-5), "−5", 38.0)].spacing(6),
        ]
        .spacing(6)
        .align_x(Alignment::Center);

        let time_row = row![hour_col, time, min_col].spacing(20).align_y(Alignment::Center);

        let labels = day_labels();
        let mut day_row = row![].spacing(6);
        for (i, l) in labels.iter().enumerate() {
            let d = i as u8;
            let on = self.draft.days.contains(&d);
            let b = button(text(*l).size(12).font(ui_font()).align_x(Alignment::Center))
                .on_press(Msg::ToggleDay(d))
                .style(if on { accent_button_style } else { neutral_button_style })
                .width(Length::Fixed(46.0))
                .padding(9);
            day_row = day_row.push(b);
        }

        let repeat_summary = text(if self.draft.days.is_empty() {
            "Repeats every day".to_string()
        } else {
            format!("Repeats {}", days_text(&self.draft.days))
        })
        .size(11)
        .font(ui_font())
        .style(|_| iced::widget::text::Style { color: Some(MUTED) });

        let label_input = text_input("Label", &self.draft.label)
            .on_input(Msg::LabelChanged)
            .padding(12)
            .size(14)
            .font(ui_font());

        let save = button(text("SAVE").size(15).font(ui_font()).align_x(Alignment::Center))
            .on_press(Msg::Save)
            .style(accent_button_style)
            .width(Length::Fixed(150.0))
            .padding(14);
        let cancel = button(text("CANCEL").size(15).font(ui_font()).align_x(Alignment::Center))
            .on_press(Msg::Cancel)
            .style(neutral_button_style)
            .width(Length::Fixed(150.0))
            .padding(14);

        let heading = text(if self.draft.id.is_some() { "EDIT ALARM" } else { "NEW ALARM" })
            .size(16)
            .font(ui_font())
            .style(|_| iced::widget::text::Style { color: Some(TEXT) });

        let enabled_btn = button(
            text(if self.draft.enabled { "ON" } else { "OFF" }).size(12).font(ui_font()).align_x(Alignment::Center),
        )
        .on_press(Msg::ToggleDraftEnabled)
        .style(if self.draft.enabled { accent_button_style } else { neutral_button_style })
        .width(Length::Fixed(64.0))
        .padding(9);
        let enabled_row = row![
            text("Enabled").size(12).font(ui_font()).style(|_| iced::widget::text::Style { color: Some(MUTED) }),
            container(text("")).width(Length::Fill),
            enabled_btn,
        ]
        .align_y(Alignment::Center)
        .width(Length::Fill);

        let card = container(
            column![
                heading,
                time_row,
                day_row,
                repeat_summary,
                label_input,
                enabled_row,
                row![save, cancel].spacing(12),
            ]
            .spacing(18)
            .align_x(Alignment::Center),
        )
        .style(card_style(BORDER))
        .padding(32)
        .width(Length::Fixed(460.0));

        container(card)
            .width(Length::Fill)
            .height(Length::Fill)
            .center_x(Length::Fill)
            .center_y(Length::Fill)
            .style(|_| container::Style { background: Some(Background::Color(BG)), ..Default::default() })
            .into()
    }

    fn view(&self) -> Element<'_, Msg> {
        match self.screen {
            Screen::Dashboard => self.dashboard(),
            Screen::Editor => self.editor(),
        }
    }
}

fn boot() -> (App, Task<Msg>) {
    let mut app = App::default();
    if std::env::var("ALARM_GUI_START_EDITOR").is_ok() {
        app.draft = Draft::new();
        app.screen = Screen::Editor;
    }
    (app, Task::perform(async {}, |_| Msg::Refresh))
}

fn main() -> iced::Result {
    if std::env::var("WAYLAND_DISPLAY").is_err() && std::env::var("DISPLAY").is_err() {
        eprintln!("alarm-gui: no graphical session detected (WAYLAND_DISPLAY/DISPLAY not set).");
        eprintln!("Run it from a terminal inside your Hyprland session, or launch it from the app launcher.");
        std::process::exit(1);
    }
    iced::application(boot, App::update, App::view)
        .title("Alarm Clock")
        .theme(|_: &App| dark_theme())
        .subscription(App::subscription)
        .font(MONO)
        .font(MONO_BOLD)
        .window_size(iced::Size::new(520.0, 640.0))
        .run()
}