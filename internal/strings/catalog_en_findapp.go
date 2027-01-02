package strings

import . "github.com/antresol-app/antresol-addon-torrents/internal/corecopy/i18n"

// The app protocol of «Смотреть сейчас» and «Скачать» (internal/find/app.go):
// the labels, steps and answers a native app shows as the server gives them.
func init() {
	Register(EN, map[string]string{
		// the ways and the search
		"Смотреть сейчас":  "Watch Now",
		"Скачать":          "Download",
		"Найти и добавить": "Find and Add",
		// the search's cards of music, books and audiobooks
		"Добавить":             "Add",
		"Что добавить":         "What to Add",
		"Книга":                "Book",
		"Аудиокнига":           "Audiobook",
		"Альбом":               "Album",
		"Antresol выберет сам": "Antresol picks it",
		"Искать в источниках":  "Search the sources",
		// the steps
		"Сезон %d":           "Season %d",
		"Серия %d":           "Episode %d",
		"Сезон":              "Season",
		"Серия":              "Episode",
		"Сезонов не нашлось": "No seasons found",
		"Все сезоны":         "All Seasons",
		"Серий не нашлось":   "No episodes found",
		"Качество":           "Quality",
		"Любое":              "Any",
		"Любое качество":     "Any quality",
		"Antresol выберет лучшую раздачу в этом качестве, а если такой нет — лучшую в другом.": "Antresol picks the best release in this quality, or the best one in another if there is none.",
		"Раздачи":        "Releases",
		"Лучшая раздача": "Best release",
		"Лучшая раздача каждого сезона": "Best release of each season",
		"Ниже — раздачи сразу нескольких сезонов. «Лучшая раздача каждого сезона» ищет раздачу отдельно для каждого сезона.": "Below are releases of several seasons at once. “Best release of each season” looks for a release of each season separately.",
		"Подходящих раздач не нашлось.":                                                  "No suitable releases found.",
		"Лучшие — сверху. Antresol учитывает качество, озвучку и сколько людей раздают.": "Best first. Antresol weighs quality, audio and how many people are sharing.",
		"В качестве %s раздач нет, показаны остальные.":                                  "No releases in %s, showing the others.",
		"Не ответили: %s. Остальные источники проверены.":                                "No response from: %s. The other sources were checked.",
		// a release's lines
		"Раздают: %d":         "Sharing: %d",
		"весь сезон":          "full season",
		"Только Dolby Vision": "Dolby Vision only",
		"Субтитры: %s":        "Subtitles: %s",
		"Субтитры":            "Subtitles",
		"Б":                   "B",
		"КБ":                  "KB",
		"МБ":                  "MB",
		"ГБ":                  "GB",
		"ТБ":                  "TB",
		// the answers
		"Загрузка началась":           "Download started",
		"Загрузка сезона %d началась": "Season %d download started",
		"Ждёт места на диске: загрузка начнётся, когда освободится место.":             "Waiting for disk space: the download starts when space is freed.",
		"Ищем раздачи для сезонов: %s. Они появятся в «Загрузках» по мере готовности.": "Searching releases for seasons: %s. They show up in Downloads as they are found.",
		"Уже есть или скачиваются: %s.":                                                "Already there or downloading: %s.",
		"Все сезоны уже на сервере или скачиваются.":                                   "All seasons are already on the server or downloading.",
		"Поиск раздач для всех сезонов уже идёт.":                                      "The search for releases of all seasons is already running.",
		"Загрузка отменена": "Download cancelled",
		"Нечего отменять":   "Nothing to cancel",
		// the download's ring
		"Скачано %d%%":   "Downloaded %d%%",
		"Приостановлено": "Paused",
		"Скачано":        "Downloaded",
	})
	RegisterPlural(EN, "сезон", "сезона", "сезонов", "season", "seasons")
}
