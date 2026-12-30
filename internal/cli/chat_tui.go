package cli

import (
	"fmt"
	"image/color"
	"sort"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/glamour/v2"
	"charm.land/lipgloss/v2"
)

// Styles for the chat interface
var (
	primaryColor   color.Color = lipgloss.Color("#7C3AED")
	secondaryColor = lipgloss.Color("#06B6D4")
	mutedColor     = lipgloss.Color("#6B7280")
	errorColor     = lipgloss.Color("#EF4444")
	successColor   = lipgloss.Color("#10B981")

	appStyle = lipgloss.NewStyle().Padding(1, 2)

	headerStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(primaryColor).
			BorderStyle(lipgloss.RoundedBorder()).
			BorderForeground(primaryColor).
			Padding(0, 2).
			MarginBottom(1)

	userStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(primaryColor).
			Padding(0, 1).
			Bold(true)

	assistantStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFFFFF")).
			Background(secondaryColor).
			Padding(0, 1).
			Bold(true)

	userMsgStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#E5E7EB")).
			PaddingLeft(2).
			MarginBottom(1)

	inputStyle = lipgloss.NewStyle().
			BorderStyle(lipgloss.RoundedBorder()).
			BorderForeground(primaryColor).
			Padding(0, 1)

	statusStyle = lipgloss.NewStyle().
			Foreground(mutedColor).
			Italic(true).
			MarginTop(1)

	helpStyle = lipgloss.NewStyle().
			Foreground(mutedColor).
			Italic(true)

	errorMsgStyle = lipgloss.NewStyle().
			Foreground(errorColor).
			Bold(true)

	modelSelectorStyle = lipgloss.NewStyle().
				Foreground(successColor).
				Bold(true)
)

// View states
type viewState int

const (
	viewChat viewState = iota
	viewModelSelector
	viewConversationPicker
)

type chatMessage struct {
	Role    string
	Content string
}

// Model item for the list component
type modelItem struct {
	id      string
	ownedBy string
}

func (i modelItem) Title() string       { return i.id }
func (i modelItem) Description() string { return fmt.Sprintf("Owned by: %s", i.ownedBy) }
func (i modelItem) FilterValue() string { return i.id }

// Conversation item for the list component
type conversationItem struct {
	id        string
	title     string
	updatedAt string
	model     string
}

func (i conversationItem) Title() string       { return i.title }
func (i conversationItem) Description() string { return fmt.Sprintf("%s • %s", i.updatedAt, i.model) }
func (i conversationItem) FilterValue() string { return i.title }

type chatModel struct {
	textarea             textarea.Model
	viewport             viewport.Model
	modelList            list.Model
	conversationList     list.Model
	spinner              spinner.Model
	glamourRenderer      *glamour.TermRenderer
	messages             []chatMessage
	apiMessages          []client.ChatMessage
	apiClient            *client.Client
	loading              bool
	loadingModels        bool
	loadingConversations bool
	currentResponse      strings.Builder
	err                  error
	width                int
	height               int
	ready                bool
	model                string
	baseURL              string
	viewState            viewState
	availableModels      []client.Model
	currentConversation  *Conversation
}

type responseMsg struct {
	content string
	err     error
}

type modelsMsg struct {
	models []client.Model
	err    error
}

type conversationsMsg struct {
	conversations []Conversation
	err           error
}

func newChatModel(sessionMsgs []client.ChatMessage) chatModel {
	ta := textarea.New()
	ta.Placeholder = "Ask me anything..."
	ta.Focus()
	ta.CharLimit = 4000
	ta.SetWidth(60)
	ta.SetHeight(3)
	ta.ShowLineNumbers = false
	ta.KeyMap.InsertNewline.SetEnabled(false)

	sp := spinner.New(spinner.WithSpinner(spinner.Dot), spinner.WithStyle(lipgloss.NewStyle().Foreground(primaryColor)))

	// Custom glamour style based on dark theme but with proper header rendering
	customStyle := `{
		"document": { "block_prefix": "\n", "block_suffix": "\n", "color": "252", "margin": 2 },
		"block_quote": { "indent": 1, "indent_token": "│ ", "color": "244" },
		"paragraph": {},
		"list": { "level_indent": 2 },
		"heading": { "block_suffix": "\n", "color": "39", "bold": true },
		"h1": { "prefix": "", "suffix": "", "color": "#FFFFFF", "background_color": "63", "bold": true },
		"h2": { "prefix": "", "color": "141", "bold": true },
		"h3": { "prefix": "", "color": "111", "bold": true },
		"h4": { "prefix": "", "color": "81", "bold": true },
		"h5": { "prefix": "", "color": "51", "bold": true },
		"h6": { "prefix": "", "color": "44", "bold": false },
		"text": {},
		"strikethrough": { "crossed_out": true },
		"emph": { "italic": true },
		"strong": { "bold": true },
		"hr": { "color": "240", "format": "\n────────────────────\n" },
		"item": { "block_prefix": "• " },
		"enumeration": { "block_prefix": ". " },
		"task": { "ticked": "[✓] ", "unticked": "[ ] " },
		"link": { "color": "30", "underline": true },
		"link_text": { "color": "35", "bold": true },
		"image": { "color": "212", "underline": true },
		"image_text": { "color": "243", "format": "Image: {{.text}} →" },
		"code": { "prefix": " ", "suffix": " ", "color": "203", "background_color": "236" },
		"code_block": { "color": "244", "margin": 2, "chroma": {
			"text": { "color": "#C4C4C4" },
			"error": { "color": "#F1F1F1", "background_color": "#F05B5B" },
			"comment": { "color": "#676767" },
			"keyword": { "color": "#00AAFF" },
			"keyword_reserved": { "color": "#FF5FD2" },
			"keyword_type": { "color": "#6E6ED8" },
			"operator": { "color": "#EF8080" },
			"punctuation": { "color": "#E8E8A8" },
			"name": { "color": "#C4C4C4" },
			"name_function": { "color": "#00D787" },
			"literal_number": { "color": "#6EEFC0" },
			"literal_string": { "color": "#C69669" },
			"background": { "background_color": "#373737" }
		}},
		"table": {},
		"html_block": {},
		"html_span": {}
	}`

	renderer, _ := glamour.NewTermRenderer(
		glamour.WithStylesFromJSONBytes([]byte(customStyle)),
		glamour.WithWordWrap(80),
	)

	vp := viewport.New(viewport.WithWidth(80), viewport.WithHeight(20))
	vp.KeyMap = scrollKeys
	vp.SetContent("")

	// Create list delegate with custom styling
	delegate := list.NewDefaultDelegate()
	delegate.Styles.SelectedTitle = delegate.Styles.SelectedTitle.
		Foreground(primaryColor).
		BorderForeground(primaryColor)
	delegate.Styles.SelectedDesc = delegate.Styles.SelectedDesc.
		Foreground(secondaryColor)

	ml := list.New([]list.Item{}, delegate, 60, 20)
	ml.Title = "🔧 Select Model"
	ml.SetShowStatusBar(true)
	ml.SetFilteringEnabled(true)
	ml.Styles.Title = headerStyle

	// Create conversation list with same styling (title disabled - we render custom header)
	cl := list.New([]list.Item{}, delegate, 60, 20)
	cl.SetShowTitle(false)
	cl.SetShowStatusBar(true)
	cl.SetFilteringEnabled(true)

	// Start with a new conversation
	conv := newConversation(cfg.Model)

	m := chatModel{
		textarea:            ta,
		viewport:            vp,
		modelList:           ml,
		conversationList:    cl,
		spinner:             sp,
		glamourRenderer:     renderer,
		messages:            []chatMessage{},
		apiMessages:         conv.Messages,
		apiClient:           client.NewClient(cfg.BaseURL, cfg.APIKey, cfg.Model),
		model:               cfg.Model,
		baseURL:             cfg.BaseURL,
		viewState:           viewChat,
		currentConversation: conv,
	}

	// Seed from a resumed session if messages were loaded.
	if len(sessionMsgs) > 0 {
		m.apiMessages = ensureSystemMessage(conv.Messages[0].Content, sessionMsgs)
		m.messages = apiMessagesToDisplay(m.apiMessages)
		m.currentConversation.Messages = m.apiMessages
	}

	return m
}

func (m chatModel) Init() tea.Cmd {
	cmds := []tea.Cmd{textarea.Blink, m.spinner.Tick}
	// If starting in resume mode, fetch conversations
	if m.loadingConversations {
		cmds = append(cmds, m.fetchConversations())
	}
	return tea.Batch(cmds...)
}

func (m chatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var tiCmd, vpCmd, spCmd, listCmd tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		// Handle model selector view
		if m.viewState == viewModelSelector {
			switch msg.String() {
			case "ctrl+c", "esc":
				m.viewState = viewChat
				m.textarea.Focus()
				return m, nil
			case "enter":
				if !m.loadingModels {
					selected := m.modelList.SelectedItem()
					if selected != nil {
						item := selected.(modelItem)
						m.model = item.id
						m.apiClient = client.NewClient(cfg.BaseURL, cfg.APIKey, m.model)
						m.messages = append(m.messages, chatMessage{
							Role:    "system",
							Content: fmt.Sprintf("✓ Switched to model: %s", m.model),
						})
						m.updateViewport()
					}
					m.viewState = viewChat
					m.textarea.Focus()
					return m, nil
				}
			}
			m.modelList, listCmd = m.modelList.Update(msg)
			return m, listCmd
		}

		// Handle conversation picker view
		if m.viewState == viewConversationPicker {
			switch msg.String() {
			case "ctrl+c", "esc":
				m.viewState = viewChat
				m.textarea.Focus()
				return m, nil
			case "enter":
				if !m.loadingConversations {
					selected := m.conversationList.SelectedItem()
					if selected != nil {
						item := selected.(conversationItem)
						conv, err := loadConversation(item.id)
						if err == nil {
							m.currentConversation = conv
							m.model = conv.Model
							m.apiMessages = conv.Messages
							m.apiClient = client.NewClient(cfg.BaseURL, cfg.APIKey, m.model)
							// Rebuild display messages from conversation
							m.messages = []chatMessage{}
							for _, msg := range conv.Messages {
								if msg.Role != "system" {
									m.messages = append(m.messages, chatMessage{Role: msg.Role, Content: msg.Content})
								}
							}
							m.updateViewport()
							m.viewport.GotoBottom()
						}
					}
					m.viewState = viewChat
					m.textarea.Focus()
					return m, nil
				}
			case "n":
				// Start new conversation
				conv := newConversation(m.model)
				m.currentConversation = conv
				m.apiMessages = conv.Messages
				m.messages = []chatMessage{}
				m.updateViewport()
				m.viewState = viewChat
				m.textarea.Focus()
				return m, nil
			}
			m.conversationList, listCmd = m.conversationList.Update(msg)
			return m, listCmd
		}

		// Handle chat view
		switch msg.String() {
		case "ctrl+c", "esc":
			// Auto-save before quitting
			if len(m.apiMessages) > 1 {
				m.currentConversation.Messages = m.apiMessages
				m.currentConversation.Model = m.model
				_ = saveConversation(m.currentConversation)
			}
			return m, tea.Quit

		case "ctrl+o":
			// Ctrl+O opens model selector (if not loading)
			if !m.loading {
				m.viewState = viewModelSelector
				m.loadingModels = true
				return m, m.fetchModels()
			}

		case "ctrl+h":
			// Ctrl+H opens conversation history picker
			if !m.loading {
				m.viewState = viewConversationPicker
				m.loadingConversations = true
				return m, m.fetchConversations()
			}

		case "enter":
			if m.loading {
				return m, nil
			}

			input := strings.TrimSpace(m.textarea.Value())
			if input == "" {
				return m, nil
			}

			switch input {
			case "exit", "quit", "q":
				return m, tea.Quit
			case "/clear":
				m.messages = []chatMessage{}
				m.apiMessages = m.apiMessages[:1]
				m.updateViewport()
				m.textarea.Reset()
				return m, nil
			case "/help":
				helpText := "\nCommands:\n  /clear   - Clear current chat\n  /new     - Start new conversation\n  /history - Browse conversations\n  /model   - Select model\n  /help    - Show help\n  exit     - End chat (auto-saves)\n"
				m.messages = append(m.messages, chatMessage{Role: "system", Content: helpText})
				m.updateViewport()
				m.textarea.Reset()
				return m, nil
			case "/history":
				m.viewState = viewConversationPicker
				m.loadingConversations = true
				m.textarea.Reset()
				return m, m.fetchConversations()
			case "/new":
				// Save current conversation if it has messages
				if len(m.apiMessages) > 1 {
					m.currentConversation.Messages = m.apiMessages
					m.currentConversation.Model = m.model
					_ = saveConversation(m.currentConversation)
				}
				// Start fresh
				conv := newConversation(m.model)
				m.currentConversation = conv
				m.apiMessages = conv.Messages
				m.messages = []chatMessage{}
				m.viewport.SetContent("")
				m.messages = append(m.messages, chatMessage{Role: "system", Content: "✓ Started new conversation"})
				m.updateViewport()
				m.textarea.Reset()
				return m, nil
			case "/model":
				m.viewState = viewModelSelector
				m.loadingModels = true
				m.textarea.Reset()
				return m, m.fetchModels()
			}

			m.messages = append(m.messages, chatMessage{Role: "user", Content: input})
			m.apiMessages = append(m.apiMessages, client.ChatMessage{Role: "user", Content: input})
			m.currentResponse.Reset()
			m.messages = append(m.messages, chatMessage{Role: "assistant", Content: ""})
			m.updateViewport()
			m.textarea.Reset()
			m.loading = true
			m.err = nil

			return m, tea.Batch(m.spinner.Tick, m.sendMessage())
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height

		vpWidth := msg.Width - 4
		vpHeight := msg.Height - 14
		if vpHeight < 5 {
			vpHeight = 5
		}
		if vpWidth < 20 {
			vpWidth = 20
		}

		m.viewport.SetWidth(vpWidth)
		m.viewport.SetHeight(vpHeight)
		m.textarea.SetWidth(vpWidth - 2)
		m.modelList.SetWidth(vpWidth)
		m.modelList.SetHeight(vpHeight)

		if !m.ready {
			m.ready = true
		}
		m.updateViewport()

	case modelsMsg:
		m.loadingModels = false
		if msg.err != nil {
			m.err = msg.err
			m.viewState = viewChat
			m.textarea.Focus()
			return m, nil
		}

		m.availableModels = msg.models
		items := make([]list.Item, len(msg.models))
		for i, model := range msg.models {
			items[i] = modelItem{id: model.ID, ownedBy: model.OwnedBy}
		}
		m.modelList.SetItems(items)

		// Pre-select current model if it exists
		for i, model := range msg.models {
			if model.ID == m.model {
				m.modelList.Select(i)
				break
			}
		}
		return m, nil

	case responseMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			if len(m.apiMessages) > 1 {
				m.apiMessages = m.apiMessages[:len(m.apiMessages)-1]
			}
			if len(m.messages) > 0 {
				m.messages = m.messages[:len(m.messages)-1]
			}
		} else {
			if len(m.messages) > 0 {
				m.messages[len(m.messages)-1].Content = msg.content
			}
			m.apiMessages = append(m.apiMessages, client.ChatMessage{Role: "assistant", Content: msg.content})

			// Auto-save after each message
			m.currentConversation.Messages = m.apiMessages
			m.currentConversation.Model = m.model
			_ = saveConversation(m.currentConversation)
		}
		m.updateViewport()
		m.viewport.GotoBottom()
		return m, nil

	case conversationsMsg:
		m.loadingConversations = false
		if msg.err != nil {
			m.err = msg.err
			m.viewState = viewChat
			m.textarea.Focus()
			return m, nil
		}

		items := make([]list.Item, len(msg.conversations))
		for i, conv := range msg.conversations {
			items[i] = conversationItem{
				id:        conv.ID,
				title:     conv.Title,
				updatedAt: conv.UpdatedAt.Format("Jan 2 15:04"),
				model:     conv.Model,
			}
		}
		m.conversationList.SetItems(items)
		return m, nil

	case spinner.TickMsg:
		if m.loading || m.loadingModels || m.loadingConversations {
			m.spinner, spCmd = m.spinner.Update(msg)
			m.updateViewport()
			return m, spCmd
		}
	}

	if m.viewState == viewModelSelector {
		m.modelList, listCmd = m.modelList.Update(msg)
		return m, listCmd
	}

	if !m.loading {
		m.textarea, tiCmd = m.textarea.Update(msg)
	}
	m.viewport, vpCmd = m.viewport.Update(msg)

	return m, tea.Batch(tiCmd, vpCmd, spCmd)
}

func (m *chatModel) fetchModels() tea.Cmd {
	return func() tea.Msg {
		resp, err := m.apiClient.ListModels()
		if err != nil {
			return modelsMsg{err: err}
		}

		// Sort models alphabetically by ID
		models := resp.Data
		sort.Slice(models, func(i, j int) bool {
			return models[i].ID < models[j].ID
		})

		return modelsMsg{models: models}
	}
}

func (m *chatModel) fetchConversations() tea.Cmd {
	return func() tea.Msg {
		conversations, err := listConversations()
		if err != nil {
			return conversationsMsg{err: err}
		}
		return conversationsMsg{conversations: conversations}
	}
}

func (m *chatModel) sendMessage() tea.Cmd {
	return func() tea.Msg {
		var fullContent strings.Builder

		if cfg.Stream {
			err := m.apiClient.ChatCompletionStream(m.apiMessages, cfg.MaxTokens, cfg.Temperature, func(content string) {
				fullContent.WriteString(content)
			})
			if err != nil {
				return responseMsg{err: err}
			}
			return responseMsg{content: fullContent.String()}
		}

		resp, err := m.apiClient.ChatCompletion(m.apiMessages, cfg.MaxTokens, cfg.Temperature)
		if err != nil {
			return responseMsg{err: err}
		}
		if len(resp.Choices) == 0 {
			return responseMsg{err: fmt.Errorf("no response from API")}
		}
		return responseMsg{content: resp.Choices[0].Message.Content}
	}
}

func (m *chatModel) updateViewport() {
	if len(m.messages) == 0 {
		m.viewport.SetContent(welcomeArt(m.viewport.Width(), m.viewport.Height()))
		return
	}
	var content strings.Builder

	for _, msg := range m.messages {
		switch msg.Role {
		case "user":
			content.WriteString(userStyle.Render(" You ") + "\n")
			content.WriteString(userMsgStyle.Render(msg.Content) + "\n\n")
		case "assistant":
			content.WriteString(assistantStyle.Render(" Assistant ") + "\n")
			if m.glamourRenderer != nil && msg.Content != "" {
				rendered, err := m.glamourRenderer.Render(msg.Content)
				if err == nil {
					content.WriteString(rendered + "\n")
				} else {
					content.WriteString(msg.Content + "\n\n")
				}
			} else if msg.Content != "" {
				content.WriteString(msg.Content + "\n\n")
			}
		case "system":
			content.WriteString(helpStyle.Render(msg.Content) + "\n\n")
		}
	}

	m.viewport.SetContent(content.String())
}

func (m chatModel) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

// render is the whole screen as text.
func (m chatModel) render() string {
	if !m.ready {
		return "\n  Initializing..."
	}

	// Model selector view
	if m.viewState == viewModelSelector {
		var b strings.Builder
		header := headerStyle.Render("🦙 LlamaTerm - Model Selector")
		b.WriteString(header + "\n\n")

		if m.loadingModels {
			b.WriteString(m.spinner.View() + " Loading models...\n")
		} else {
			b.WriteString(m.modelList.View())
		}

		b.WriteString("\n")
		b.WriteString(helpStyle.Render("Enter to select • / to filter • Esc to cancel"))

		return appStyle.Render(b.String())
	}

	// Conversation picker view
	if m.viewState == viewConversationPicker {
		var b strings.Builder
		header := headerStyle.Render("Conversations")
		b.WriteString(header + "\n\n")

		if m.loadingConversations {
			b.WriteString(m.spinner.View() + " Loading conversations...\n")
		} else {
			b.WriteString(m.conversationList.View())
		}

		b.WriteString("\n")
		b.WriteString(helpStyle.Render("Enter to resume • n for new • / to filter • Esc to cancel"))

		return appStyle.Render(b.String())
	}

	// Chat view
	var b strings.Builder

	header := headerStyle.Render("🦙 LlamaTerm Chat")
	modelBadge := modelSelectorStyle.Render(fmt.Sprintf("[%s]", m.model))
	status := fmt.Sprintf("Model: %s • API: %s", modelBadge, m.baseURL)
	if activeRole != nil {
		status += " • Role: " + activeRole.Name
	}
	modelInfo := statusStyle.Render(status)
	b.WriteString(header + "\n")
	b.WriteString(modelInfo + "\n\n")

	b.WriteString(m.viewport.View())
	b.WriteString("\n")

	if m.err != nil {
		b.WriteString(errorMsgStyle.Render("Error: "+m.err.Error()) + "\n")
	}

	if m.loading {
		b.WriteString(m.spinner.View() + " Thinking...\n")
	} else {
		b.WriteString(inputStyle.Render(m.textarea.View()))
		b.WriteString("\n")
	}

	b.WriteString(helpStyle.Render("Enter send • Ctrl+H history • Ctrl+O model • /help • Ctrl+C quit • tools: lt chat --agent"))

	return appStyle.Render(b.String())
}

func runChatTUI(resume bool) error {
	var sessionMsgs []client.ChatMessage
	if sessionName != "" {
		sess, err := loadSessionFull(sessionName)
		if err != nil {
			return err
		}
		if sess != nil {
			if notice := sessionMismatchNotice(sess.Model, cfg.Model); notice != "" {
				fmt.Println(notice)
			}
			// Pass the stored history through untouched; newChatModel guarantees
			// a leading system message with the correct prompt.
			sessionMsgs = sess.Messages
		}
	}

	model := newChatModel(sessionMsgs)

	// If resume flag is set, start in conversation picker view
	if resume {
		model.viewState = viewConversationPicker
		model.loadingConversations = true
	}

	p := tea.NewProgram(model)
	_, err := p.Run()

	// Persist session state on exit.
	if sessionName != "" && err == nil {
		if serr := saveSession(sessionName, cfg.Model, model.apiMessages); serr != nil {
			return serr
		}
	}
	return err
}
