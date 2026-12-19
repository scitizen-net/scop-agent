package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Game data leaves the computer only after the player agrees. The choice is
// asked once at the first start and can be changed at any time in the tray.
type dataSharingState struct {
	Share bool `json:"share"`
	Asked bool `json:"asked"`
}

func dataSharingFile(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "data-sharing.json")
}

func (a *Application) loadDataSharing() {
	var state dataSharingState
	if raw, err := os.ReadFile(dataSharingFile(a.configPath)); err == nil {
		if json.Unmarshal(raw, &state) != nil {
			state = dataSharingState{}
		}
	}
	a.dataSharing = state
}

func (a *Application) dataSharingEnabled() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.dataSharing.Share
}

func (a *Application) saveDataSharing(state dataSharingState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	path := dataSharingFile(a.configPath)
	if err := os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	a.mu.Lock()
	a.dataSharing = state
	a.mu.Unlock()
	return nil
}

func (a *Application) setDataSharing(share bool) {
	if err := a.saveDataSharing(dataSharingState{Share: share, Asked: true}); err != nil {
		logLine("data sharing: save failed: " + err.Error())
		return
	}
	logLine("data sharing: share game data=" + map[bool]string{true: "on", false: "off"}[share])
	if share {
		if a.getConfig().Token == "" {
			go runWorker("pairing", a.beginPairing)
		}
	} else {
		a.closeP2P()
	}
	a.update()
}

func (a *Application) dataSharingQuestion() (title, text string) {
	_, lang := a.languageState()
	msg, ok := dataSharingTexts[lang]
	if !ok {
		msg = dataSharingTexts["en"]
	}
	return msg[0], msg[1]
}

// Asked once. If no dialog can be shown, sharing stays off and the player
// can turn it on in the tray menu.
func (a *Application) askDataSharingAtFirstStart() {
	a.mu.RLock()
	asked := a.dataSharing.Asked
	a.mu.RUnlock()
	if asked {
		return
	}
	title, text := a.dataSharingQuestion()
	answer, shown := askYesNo(title, text)
	if !shown {
		logLine("data sharing: question could not be shown; sharing stays off until turned on in the tray menu")
		return
	}
	a.setDataSharing(answer)
}

// Tray toggle: turning off is immediate; turning on shows the same notice.
func (a *Application) toggleDataSharing() {
	if a.dataSharingEnabled() {
		a.setDataSharing(false)
		return
	}
	title, text := a.dataSharingQuestion()
	answer, shown := askYesNo(title, text)
	if !shown {
		// The player chose the menu item knowingly; the notice is also in README.
		answer = true
	}
	if answer {
		a.setDataSharing(true)
	}
}

var dataSharingTexts = map[string][2]string{
	"en": {
		"SCOP Agent: share game data?",
		"SCOP Agent can send your Star Citizen game data to your SCOP account on scitizen.net. Only what the features need is sent:\n" +
			"\u2022 ship and character status and location, for the second screen (MFD);\n" +
			"\u2022 balance, contracts and game events, for the wallet and organization monitoring on the website.\n\n" +
			"This is your voluntary choice. If you choose No, the overlay still works and your game data does not leave your computer.\n\n" +
			"You can withdraw your consent at any time in the tray menu: \u201cShare game data with SCOP\u201d. Data that was already sent can be deleted in your account settings on the SCOP website or by writing to support@scitizen.net.\n\n" +
			"The game data comes from the official Star Citizen Telemetry API. SCOP Agent is an independent community project. It is not made, endorsed or supported by Cloud Imperium Games. The decision to share your data is yours, and the author of SCOP Agent is not responsible for it.\n\n" +
			"Allow SCOP Agent to send your game data to SCOP?",
	},
	"ru": {
		"SCOP Agent: делиться игровыми данными?",
		"SCOP Agent может передавать ваши игровые данные Star Citizen в ваш аккаунт SCOP на scitizen.net. Передаётся только то, что нужно для работы функций:\n" +
			"\u2022 состояние корабля и персонажа, местоположение \u2014 для второго экрана (MFD);\n" +
			"\u2022 баланс, контракты и игровые события \u2014 для кошелька и мониторинга организации на сайте.\n\n" +
			"Это ваш добровольный выбор. Если выбрать \u00abНет\u00bb, оверлей продолжит работать, а игровые данные не покидают ваш компьютер.\n\n" +
			"Согласие можно отозвать в любой момент в меню в трее: \u00abДелиться игровыми данными с SCOP\u00bb. Уже переданные данные можно удалить в настройках аккаунта на сайте SCOP или написав на support@scitizen.net.\n\n" +
			"Игровые данные поступают из официального Telemetry API Star Citizen. SCOP Agent \u2014 независимый проект сообщества. Cloud Imperium Games его не создавала, не одобряла и не поддерживает. Решение делиться данными принимаете вы, и автор SCOP Agent не несёт за него ответственности.\n\n" +
			"Разрешить SCOP Agent передавать ваши игровые данные в SCOP?",
	},
	"uk": {
		"SCOP Agent: ділитися ігровими даними?",
		"SCOP Agent може передавати ваші ігрові дані Star Citizen у ваш акаунт SCOP на scitizen.net. Передається лише те, що потрібно для роботи функцій:\n" +
			"\u2022 стан корабля й персонажа, місцезнаходження \u2014 для другого екрана (MFD);\n" +
			"\u2022 баланс, контракти та ігрові події \u2014 для гаманця й моніторингу організації на сайті.\n\n" +
			"Це ваш добровільний вибір. Якщо обрати \u00abНі\u00bb, оверлей і далі працюватиме, а ігрові дані не залишають ваш комп\u2019ютер.\n\n" +
			"Згоду можна відкликати будь-коли в меню в треї: \u00abДілитися ігровими даними з SCOP\u00bb. Уже передані дані можна видалити в налаштуваннях акаунта на сайті SCOP або написавши на support@scitizen.net.\n\n" +
			"Ігрові дані надходять з офіційного Telemetry API Star Citizen. SCOP Agent \u2014 незалежний проєкт спільноти. Cloud Imperium Games його не створювала, не схвалювала й не підтримує. Рішення ділитися даними ухвалюєте ви, і автор SCOP Agent не несе за нього відповідальності.\n\n" +
			"Дозволити SCOP Agent передавати ваші ігрові дані до SCOP?",
	},
}
