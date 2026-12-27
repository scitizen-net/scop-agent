package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const appVersion = "0.14.0"

// Locale is a desktop-only setting. Never write it to WordPress preferences:
// older companion releases must continue using the same remote settings format.
var trayTranslations = map[string]map[string]string{
	"en": {
		"paste_pass":    "Paste game passphrase",
		"invalid_pass":  "Copy the game passphrase first (1–128 printable ASCII characters).",
		"unknown_build": "Unknown or unsupported game build",
		"wrong_pass":    "Passphrase rejected. Paste again.",
		"need_pass":     "Turn on Game Telemetry in the game",
		"waiting_game":  "Waiting for game telemetry",
		"no_catalog":    "Telemetry connected · actions unavailable",
		"game_ready":    "Game telemetry connected",
		"offline_title": "Telemetry unavailable", "offline_body": "Start Star Citizen.",
		"settings_hint": "For settings, visit scop.scitizen.net/agent",

		"key_menu":   "Overlay key: %s",
		"key_none":   "off",
		"key_taken":  "%s (unavailable)",
		"key_change": "Change…",
		"key_off":    "Turn off",
		"key_press":  "Press a key for the overlay",
		"key_cancel": "Esc: cancel",
		"key_busy":   "%s is used by another program",
		"key_again":  "Press another key. Esc: cancel",

		"connection_online": "Online", "connection_offline": "Offline", "webrtc_toggle": "Direct connection (WebRTC)", "share_data": "Share game data with SCOP",
		"character": "Character", "ship": "Ship", "actions": "Actions", "main_menu": "MAIN MENU", "no_metrics": "IN GAME - NO METRICS", "game_offline": "GAME OFFLINE", "more": "+%d more (site settings)", "Safe": "Safe", "Safe (Breathable)": "Safe", "Dangerous": "Dangerous", "Retracted": "Retracted", "Deployed": "Deployed", "Deploying": "Deploying", "Not supported": "Not supported", "ON": "ON", "OFF": "OFF", "Opened": "Opened", "Closed": "Closed", "Unlocked": "Unlocked", "Locked": "Locked", "Retracting": "Retracting", "NAV": "NAV", "SCM": "SCM", "Stealth": "Stealth", "Nominal": "Nominal", "Minor flashing": "Minor flashing", "Minor alert": "Minor alert", "Major flashing": "Major flashing", "Major alert": "Major alert",
		"show": "Show overlay", "hide": "Hide overlay", "hide_minimized": "Hide when game loses focus",
		"edit_tiles": "Edit tiles (drag on screen)", "open_site": "Open SCOP Agent page",
		"exit": "Exit", "language": "Language", "automatic": "System language",
		"capability_title": "Star Citizen capabilities changed", "capability_body": "%d new actions, %d new telemetry fields or values. Update SCOP Agent.",
		"update_menu": "New version available: %s", "update_title": "SCOP Agent update available",
		"update_body": "Version %s is available. Choose it in the tray menu to download.",
		"download":    "Open download page", "edit_hint": "EDIT TILES — drag to move; finish in tray",
	},
	"ru": {
		"Front end":          "Главное меню",
		"Loading":            "Загрузка",
		"In game":            "В игре",
		"Off":                "Выключено",
		"Idle":               "Ожидание",
		"Aligning":           "Выравнивание",
		"Traveling":          "В пути",
		"Cooldown":           "Остывание",
		"Inactive":           "Неактивен",
		"Flight":             "Полёт",
		"Combat":             "Бой",
		"Turret":             "Турель",
		"Missile":            "Ракеты",
		"Scanning":           "Сканирование",
		"Mining":             "Добыча",
		"Quantum navigation": "Квантовая навигация",
		"Refueling":          "Заправка",
		"Salvage":            "Утилизация",

		"paste_pass":    "Вставить пароль телеметрии",
		"invalid_pass":  "Скопируйте пароль из игры (1–128 печатных символов ASCII).",
		"unknown_build": "Неизвестная или неподдерживаемая сборка",
		"wrong_pass":    "Пароль отклонён. Вставьте заново.",
		"need_pass":     "Включите Game Telemetry в игре",
		"waiting_game":  "Ожидание телеметрии игры",
		"no_catalog":    "Телеметрия подключена · команды недоступны",
		"game_ready":    "Телеметрия игры подключена",
		"offline_title": "Телеметрия недоступна", "offline_body": "Запустите Star Citizen.",
		"settings_hint": "Для настроек зайдите на scop.scitizen.net/agent",

		"key_menu":   "Клавиша оверлея: %s",
		"key_none":   "отключена",
		"key_taken":  "%s (недоступна)",
		"key_change": "Изменить…",
		"key_off":    "Отключить",
		"key_press":  "Нажмите клавишу для оверлея",
		"key_cancel": "Esc: отмена",
		"key_busy":   "%s занята другой программой",
		"key_again":  "Нажмите другую клавишу. Esc: отмена",

		"connection_online": "Онлайн", "connection_offline": "Офлайн", "webrtc_toggle": "Прямое соединение (WebRTC)", "share_data": "Делиться игровыми данными с SCOP",
		"character": "Персонаж", "ship": "Корабль", "actions": "Действия", "main_menu": "ГЛАВНОЕ МЕНЮ", "no_metrics": "В ИГРЕ — НЕТ ДАННЫХ", "game_offline": "ИГРА НЕ ЗАПУЩЕНА", "more": "+%d ещё (настройки сайта)", "Safe": "Безопасная", "Safe (Breathable)": "Безопасная", "Dangerous": "Опасная", "Retracted": "Убрано", "Deployed": "Выпущено", "Deploying": "Выпускается", "Not supported": "Не поддерживается", "ON": "ВКЛ", "OFF": "ВЫКЛ", "Opened": "Открыты", "Closed": "Закрыты", "Unlocked": "Разблокированы", "Locked": "Заперты", "Retracting": "Убирается", "NAV": "NAV", "SCM": "SCM", "Stealth": "Скрытность", "Nominal": "Норма", "Minor flashing": "Незначительный (мигает)", "Minor alert": "Незначительный", "Major flashing": "Серьёзный (мигает)", "Major alert": "Серьёзный",
		"show": "Показать оверлей", "hide": "Скрыть оверлей", "hide_minimized": "Скрывать при сворачивании и смене окна",
		"edit_tiles": "Настроить плитки (перетаскивание)", "open_site": "Открыть страницу SCOP Agent",
		"exit": "Выход", "language": "Язык", "automatic": "Язык системы",
		"capability_title": "Новые возможности Star Citizen", "capability_body": "Новых команд: %d; новых данных: %d. Требуется обновление SCOP Agent.",
		"update_menu": "Доступна новая версия: %s", "update_title": "Обновление SCOP Agent",
		"update_body": "Доступна версия %s. Выберите её в меню в трее, чтобы скачать.",
		"download":    "Открыть страницу загрузки", "edit_hint": "ПЕРЕМЕЩЕНИЕ — перетащите плитку; завершите в трее",
	},
	"uk": {
		"Front end":          "Головне меню",
		"Loading":            "Завантаження",
		"In game":            "У грі",
		"Off":                "Вимкнено",
		"Idle":               "Очікування",
		"Aligning":           "Вирівнювання",
		"Traveling":          "У дорозі",
		"Cooldown":           "Охолодження",
		"Inactive":           "Неактивний",
		"Flight":             "Політ",
		"Combat":             "Бій",
		"Turret":             "Турель",
		"Missile":            "Ракети",
		"Scanning":           "Сканування",
		"Mining":             "Видобуток",
		"Quantum navigation": "Квантова навігація",
		"Refueling":          "Заправлення",
		"Salvage":            "Утилізація",

		"paste_pass":    "Вставити пароль телеметрії",
		"invalid_pass":  "Скопіюйте пароль із гри (1–128 друкованих символів ASCII).",
		"unknown_build": "Невідома або непідтримувана збірка",
		"wrong_pass":    "Пароль відхилено. Вставте знову.",
		"need_pass":     "Увімкніть Game Telemetry у грі",
		"waiting_game":  "Очікування телеметрії гри",
		"no_catalog":    "Телеметрію підключено · команди недоступні",
		"game_ready":    "Телеметрію гри підключено",
		"offline_title": "Телеметрія недоступна", "offline_body": "Запустіть Star Citizen.",
		"settings_hint": "Для налаштувань зайдіть на scop.scitizen.net/agent",

		"key_menu":   "Клавіша оверлея: %s",
		"key_none":   "вимкнена",
		"key_taken":  "%s (недоступна)",
		"key_change": "Змінити…",
		"key_off":    "Вимкнути",
		"key_press":  "Натисніть клавішу для оверлея",
		"key_cancel": "Esc: скасувати",
		"key_busy":   "%s зайнята іншою програмою",
		"key_again":  "Натисніть іншу клавішу. Esc: скасувати",

		"connection_online": "Онлайн", "connection_offline": "Офлайн", "webrtc_toggle": "Пряме з’єднання (WebRTC)", "share_data": "Ділитися ігровими даними з SCOP",
		"character": "Персонаж", "ship": "Корабель", "actions": "Дії", "main_menu": "ГОЛОВНЕ МЕНЮ", "no_metrics": "У ГРІ — НЕМАЄ ДАНИХ", "game_offline": "ГРА НЕ ЗАПУЩЕНА", "more": "+%d ще (налаштування сайту)", "Safe": "Безпечна", "Safe (Breathable)": "Безпечна", "Dangerous": "Небезпечна", "Retracted": "Прибрано", "Deployed": "Випущено", "Deploying": "Випускається", "Not supported": "Не підтримується", "ON": "УВІМК", "OFF": "ВИМК", "Opened": "Відчинені", "Closed": "Зачинені", "Unlocked": "Розблоковані", "Locked": "Замкнені", "Retracting": "Прибирається", "NAV": "NAV", "SCM": "SCM", "Stealth": "Прихованість", "Nominal": "Норма", "Minor flashing": "Незначний (блимає)", "Minor alert": "Незначний", "Major flashing": "Серйозний (блимає)", "Major alert": "Серйозний",
		"show": "Показати оверлей", "hide": "Приховати оверлей", "hide_minimized": "Приховувати при згортанні та зміні вікна",
		"edit_tiles": "Налаштувати плитки (перетягування)", "open_site": "Відкрити сторінку SCOP Agent",
		"exit": "Вихід", "language": "Мова", "automatic": "Мова системи",
		"capability_title": "Нові можливості Star Citizen", "capability_body": "Нових команд: %d; нових даних: %d. Потрібне оновлення SCOP Agent.",
		"update_menu": "Доступна нова версія: %s", "update_title": "Оновлення SCOP Agent",
		"update_body": "Доступна версія %s. Оберіть її в меню в треї, щоб завантажити.",
		"download":    "Відкрити сторінку завантаження", "edit_hint": "ПЕРЕМІЩЕННЯ — перетягніть плитку; завершіть у треї",
	},
}

func normalizeLanguage(locale string) string {
	locale = strings.ToLower(strings.TrimSpace(locale))
	switch {
	case locale == "ru" || strings.HasPrefix(locale, "ru-") || strings.HasPrefix(locale, "ru_"):
		return "ru"
	case locale == "uk" || strings.HasPrefix(locale, "uk-") || strings.HasPrefix(locale, "uk_"):
		return "uk"
	default:
		return "en"
	}
}

func validLanguageChoice(choice string) bool {
	return choice == "auto" || choice == "en" || choice == "ru" || choice == "uk"
}
func resolveLanguage(choice string) string {
	if choice == "auto" {
		return normalizeLanguage(platformSystemLanguage())
	}
	return normalizeLanguage(choice)
}
func languageFile(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "language.json")
}
func (a *Application) loadLanguage() {
	choice := "auto"
	if raw, err := os.ReadFile(languageFile(a.configPath)); err == nil {
		var saved struct {
			Language string `json:"language"`
		}
		if json.Unmarshal(raw, &saved) == nil && validLanguageChoice(saved.Language) {
			choice = saved.Language
		}
	}
	a.languageChoice, a.language = choice, resolveLanguage(choice)
}
func (a *Application) languageState() (choice, effective string) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if !validLanguageChoice(a.languageChoice) {
		return "auto", resolveLanguage("auto")
	}
	return a.languageChoice, a.language
}
func (a *Application) tr(key string) string {
	_, effective := a.languageState()
	if translated, ok := trayTranslations[effective][key]; ok {
		return translated
	}
	return trayTranslations["en"][key]
}
func (a *Application) setLanguage(choice string) error {
	if !validLanguageChoice(choice) {
		return os.ErrInvalid
	}
	data, err := json.Marshal(struct {
		Language string `json:"language"`
	}{choice})
	if err != nil {
		return err
	}
	path := languageFile(a.configPath)
	if err := os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	a.mu.Lock()
	a.languageChoice, a.language = choice, resolveLanguage(choice)
	a.mu.Unlock()
	a.update()
	return nil
}

// Translate only human-readable enumerations. Metric values/units and the
// server-published telemetry key catalog remain unchanged for compatibility.
func (a *Application) metricText(label string) string {
	_, lang := a.languageState()
	if translated, ok := trayTranslations[lang][label]; ok {
		return translated
	}
	return label
}
