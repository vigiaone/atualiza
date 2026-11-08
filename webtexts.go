package main

var webText = map[string]map[string]string{
	"en": {
		"lede":         "What runs on our servers and has a newer stable release upstream. Only for people with a team role.",
		"login":        "Sign in with the instance",
		"login_note":   "Only your username and role are read. The access token is revoked right after.",
		"logout":       "Sign out",
		"back":         "Back",
		"err_expired":  "The sign-in took too long or came from somewhere else. Try again.",
		"err_denied":   "Sign-in was declined on the instance.",
		"err_instance": "The instance didn't answer. Try again in a moment.",
		"err_role":     "This page is only for people with a team role.",
		"no_report":    "No round has run yet.",
		"updated":      "Last round: %s",
		"lines_behind": "to update",
		"col_image":    "Image",
		"col_current":  "Running",
		"col_latest":   "Newest",
		"col_level":    "Jump",
		"col_where":    "Where",
		"col_status":   "Status",
		"new":          "NEW",
		"pin":          "pin",
		"keeps_data":   "keeps data",
		"all_ok":       "Everything is up to date.",
		"show_all":     "Show every image",
		"show_behind":  "Only what is behind",
		"notes":        "Could not check",
		"code":         "source code",
	},
	"pt": {
		"lede":         "O que roda nos nossos servidores e já tem versão estável mais nova. Só para quem tem cargo na equipe.",
		"login":        "Entrar com a instância",
		"login_note":   "Só lemos o seu nome de usuário e o seu cargo. O token de acesso é revogado logo em seguida.",
		"logout":       "Sair",
		"back":         "Voltar",
		"err_expired":  "O login demorou demais ou veio de outro lugar. Tente de novo.",
		"err_denied":   "O login foi recusado na instância.",
		"err_instance": "A instância não respondeu. Tente de novo daqui a pouco.",
		"err_role":     "Esta página é só para quem tem cargo na equipe.",
		"no_report":    "Nenhuma rodada rodou ainda.",
		"updated":      "Última rodada: %s",
		"lines_behind": "para atualizar",
		"col_image":    "Imagem",
		"col_current":  "Rodando",
		"col_latest":   "Mais nova",
		"col_level":    "Salto",
		"col_where":    "Onde",
		"col_status":   "Situação",
		"new":          "NOVO",
		"pin":          "fixar",
		"keeps_data":   "guarda dados",
		"all_ok":       "Tudo em dia.",
		"show_all":     "Ver todas as imagens",
		"show_behind":  "Só o que está atrás",
		"notes":        "Não consegui olhar",
		"code":         "código",
	},
}

func webTexts(lang string) map[string]string {
	if t, ok := webText[lang]; ok {
		return t
	}
	return webText["en"]
}
