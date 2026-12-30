package cli

import (
	"context"
	"errors"
	"fmt"
	"image"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/charmbracelet/x/ansi"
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

func (i modelItem) Title() string       { return cleanLine(i.id) }
func (i modelItem) Description() string { return "Owned by: " + cleanLine(i.ownedBy) }
func (i modelItem) FilterValue() string { return i.id }

// Conversation item for the list component
type conversationItem struct {
	id        string
	title     string
	updatedAt string
	model     string
}

func (i conversationItem) Title() string { return cleanLine(i.title) }
func (i conversationItem) Description() string {
	return fmt.Sprintf("%s • %s", i.updatedAt, cleanLine(i.model))
}
func (i conversationItem) FilterValue() string { return i.title }

type chatModel struct {
	ui                   tuiShared
	textarea             textarea.Model
	viewport             viewport.Model
	modelList            list.Model
	conversationList     list.Model
	messages             []chatMessage
	apiMessages          []client.ChatMessage
	typed                string // the last question, without the files it names
	apiClient            *client.Client
	loading              bool
	loadingModels        bool
	loadingConversations bool
	err                  error
	width                int
	height               int
	ready                bool
	model                string
	baseURL              string
	viewState            viewState
	availableModels      []client.Model
	currentConversation  *Conversation

	// The answer that is arriving: stream is what the server sent so far,
	// shown how much of it is on the screen. events carries it from the
	// request to the screen.
	stream    string
	shown     int
	events    chan tea.Msg
	turnStart time.Time
	stop      context.CancelFunc // ends the answer that is arriving
	showLlama bool               // /llama: the welcome screen once more

	// drawn keeps the drawn form of messages; it is shared by the copies
	// Bubble Tea makes of the model.
	drawn map[drawnKey]string
	spot  *imageSpot // the mark on the welcome screen
}

type drawnKey struct {
	role, content string
	width         int
	th            *theme
}

// chatTokenMsg is a piece of the answer.
type chatTokenMsg string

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
	ui := newTUIShared()
	ta := newChatTextarea("Ask me anything…", ui.theme())

	vp := viewport.New(viewport.WithWidth(80), viewport.WithHeight(20))
	vp.KeyMap = scrollKeys

	// Start with a new conversation
	conv := newConversation(cfg.Model)

	m := chatModel{
		ui:                  ui,
		textarea:            ta,
		viewport:            vp,
		modelList:           list.New([]list.Item{}, list.NewDefaultDelegate(), 60, 20),
		conversationList:    list.New([]list.Item{}, list.NewDefaultDelegate(), 60, 20),
		messages:            []chatMessage{},
		apiMessages:         conv.Messages,
		apiClient:           client.NewClient(cfg.BaseURL, cfg.APIKey, cfg.Model),
		model:               cfg.Model,
		baseURL:             cfg.BaseURL,
		viewState:           viewChat,
		currentConversation: conv,
		events:              make(chan tea.Msg, 256),
		drawn:               map[drawnKey]string{},
	}
	m.styleLists()

	// Seed from a resumed session if messages were loaded.
	if len(sessionMsgs) > 0 {
		m.apiMessages = ensureSystemMessage(conv.Messages[0].Content, sessionMsgs)
		m.messages = apiMessagesToDisplay(m.apiMessages)
		m.currentConversation.Messages = m.apiMessages
	}

	return m
}

// styleLists gives the two pickers the colours of the theme.
func (m *chatModel) styleLists() {
	th := m.ui.theme()
	delegate := list.NewDefaultDelegate()
	delegate.Styles = list.NewDefaultItemStyles(th.dark)
	delegate.Styles.SelectedTitle = delegate.Styles.SelectedTitle.Foreground(th.sky[3]).BorderForeground(th.sky[3]).Bold(true)
	delegate.Styles.SelectedDesc = delegate.Styles.SelectedDesc.Foreground(th.muted).BorderForeground(th.sky[3])
	delegate.Styles.NormalDesc = delegate.Styles.NormalDesc.Foreground(th.faint)
	delegate.Styles.DimmedDesc = delegate.Styles.DimmedDesc.Foreground(th.faint)
	for _, l := range []*list.Model{&m.modelList, &m.conversationList} {
		l.Styles = list.DefaultStyles(th.dark)
		l.SetDelegate(delegate)
		l.SetShowTitle(false)
		l.SetShowHelp(false)
		l.SetShowStatusBar(true)
		l.SetFilteringEnabled(true)
	}
}

func (m chatModel) Init() tea.Cmd {
	cmds := []tea.Cmd{m.ui.init(), waitForAgentMsg(m.events)}
	// If starting in resume mode, fetch conversations
	if m.loadingConversations {
		cmds = append(cmds, m.fetchConversations())
	}
	return tea.Batch(cmds...)
}

// chatCommands are the commands of the chat, for the palette.
func chatCommands() []paletteItem {
	return []paletteItem{
		{"Choose a model", "/model · Ctrl+O", "/model"},
		{"Browse conversations", "/history · Ctrl+H", "/history"},
		{"Start a new conversation", "/new", "/new"},
		{"Clear this chat", "/clear", "/clear"},
		{"Show the llama", "/llama", "/llama"},
		{"Help: keys and commands", "/help", "/help"},
		{"Quit", "exit", "exit"},
	}
}

// save keeps the conversation, when there is one.
func (m *chatModel) save() {
	if len(m.apiMessages) > 1 {
		m.currentConversation.Messages = m.apiMessages
		m.currentConversation.Model = m.model
		if err := saveConversation(m.currentConversation); err != nil && m.err == nil {
			m.err = fmt.Errorf("this chat is not saved: %w", err)
		}
	}
}

// submit takes what the user sent: a command, or a message for the model. It
// reports whether the program ends.
func (m *chatModel) submit(input string) (tea.Cmd, bool) {
	if input == "" || m.loading {
		return nil, false
	}
	m.showLlama = false
	switch input {
	case "exit", "quit", "q":
		return nil, true
	case "/clear":
		m.save() // the old one stays saved
		m.currentConversation = newConversation(m.model)
		m.apiMessages = m.currentConversation.Messages
		m.messages = []chatMessage{}
		m.updateViewport()
		m.textarea.Reset()
		return nil, false
	case "/llama":
		m.showLlama = true
		m.updateViewport()
		m.textarea.Reset()
		return nil, false
	case "/help":
		m.messages = append(m.messages, chatMessage{Role: "help"})
		m.updateViewport()
		m.viewport.GotoBottom()
		m.textarea.Reset()
		return nil, false
	case "/history":
		m.viewState = viewConversationPicker
		m.loadingConversations = true
		m.textarea.Reset()
		return m.fetchConversations(), false
	case "/new":
		m.save()
		conv := newConversation(m.model)
		m.currentConversation = conv
		m.apiMessages = conv.Messages
		m.messages = []chatMessage{{Role: "system", Content: "✓ Started new conversation"}}
		m.updateViewport()
		m.textarea.Reset()
		return nil, false
	case "/model":
		m.viewState = viewModelSelector
		m.loadingModels = true
		m.textarea.Reset()
		return m.fetchModels(), false
	}

	m.typed = input
	sent, notices := expandNoted(input)
	if n := len(sent) - len(input); n > 0 {
		notices = append([]string{fmt.Sprintf("with %s characters of referenced content", formatThousands(int64(n)))}, notices...)
	}
	m.messages = append(m.messages, chatMessage{Role: "user", Content: input})
	if len(notices) > 0 {
		m.messages = append(m.messages, chatMessage{Role: "system", Content: strings.Join(notices, "\n")})
	}
	m.apiMessages = append(m.apiMessages, client.ChatMessage{Role: "user", Content: sent})
	m.stream, m.shown = "", 0
	m.messages = append(m.messages, chatMessage{Role: "assistant", Content: ""})
	m.textarea.Reset()
	m.loading = true
	m.err = nil
	m.turnStart = time.Now()
	m.ui.now = m.turnStart
	m.updateViewport()
	m.viewport.GotoBottom()
	return tea.Batch(m.ui.startFrames(), m.sendMessage()), false
}

func (m chatModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var tiCmd, vpCmd, listCmd tea.Cmd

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
				if m.conversationList.SettingFilter() {
					break // the letter belongs to the filter
				}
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

		if m.ui.palette != nil {
			run, closed := m.ui.palette.key(msg)
			if closed {
				m.ui.palette = nil
			}
			if run == "" {
				return m, nil
			}
			cmd, quit := m.submit(run)
			if quit {
				m.save()
				return m, tea.Quit
			}
			return m, cmd
		}

		// Handle chat view
		switch msg.String() {
		case "ctrl+c", "esc":
			if m.loading && m.stop != nil {
				// The first press ends the answer, the next one the chat.
				m.stop()
				m.stop = nil
				return m, nil
			}
			// Auto-save before quitting
			m.save()
			return m, tea.Quit

		case "ctrl+k":
			if !m.loading {
				m.ui.palette = &palette{items: chatCommands()}
			}
			return m, nil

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
			cmd, quit := m.submit(strings.TrimSpace(m.textarea.Value()))
			if quit {
				return m, tea.Quit
			}
			return m, cmd
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.viewport.SetWidth(m.innerWidth())
		m.textarea.SetWidth(m.innerWidth() - 4)
		for _, l := range []*list.Model{&m.modelList, &m.conversationList} {
			l.SetWidth(m.innerWidth())
			l.SetHeight(max(m.height-5, 4))
		}
		m.ready = true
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
		m.modelList.ResetFilter() // of the last time
		m.modelList.SetItems(items)

		// Pre-select current model if it exists
		for i, model := range msg.models {
			if model.ID == m.model {
				m.modelList.Select(i)
				break
			}
		}
		return m, nil

	case chatTokenMsg:
		m.stream += string(msg)
		if !m.ui.ticking {
			m.shown = len(m.stream)
			m.updateViewport()
		}
		return m, waitForAgentMsg(m.events)

	case responseMsg:
		m.loading = false
		m.stream, m.shown = "", 0
		m.err, m.stop = msg.err, nil
		if errors.Is(msg.err, context.Canceled) {
			m.err = nil // the user stopped it
		}
		if msg.err != nil && strings.TrimSpace(msg.content) == "" {
			// No answer: the question goes back into the input, to send it again.
			if n := len(m.apiMessages); n > 1 {
				if m.textarea.Value() == "" {
					m.textarea.SetValue(m.typed)
				}
				m.apiMessages = m.apiMessages[:n-1]
			}
			m.messages = m.messages[:max(len(m.messages)-1, 0)]
			for n := len(m.messages); n > 0 && m.messages[n-1].Role == "system"; n-- {
				m.messages = m.messages[:n-1] // what was attached
			}
			m.messages = m.messages[:max(len(m.messages)-1, 0)]
		} else {
			if len(m.messages) > 0 {
				m.messages[len(m.messages)-1].Content = msg.content
			}
			m.apiMessages = append(m.apiMessages, client.ChatMessage{Role: "assistant", Content: msg.content})

			// Auto-save after each message
			m.save()
		}
		m.updateViewport()
		return m, tea.Batch(waitForAgentMsg(m.events), m.ui.notifyCmd("LlamaTerm", "The answer is ready"))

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
		m.conversationList.ResetFilter() // of the last time
		m.conversationList.SetItems(items)
		return m, nil

	case frameMsg:
		before := m.shown
		if m.ui.motion {
			m.shown = revealTo(m.stream, m.shown)
		} else {
			m.shown = len(m.stream)
		}
		welcoming := !m.ui.welcome.IsZero()
		cmd := m.ui.frame(msg, m.loading)
		if m.shown != before || welcoming {
			m.updateViewport()
		}
		return m, cmd

	default:
		if m.ui.terminalSaid(msg) {
			styleTextarea(&m.textarea, m.ui.theme())
			m.styleLists()
			m.updateViewport()
			return m, nil
		}
	}

	switch m.viewState {
	case viewModelSelector:
		m.modelList, listCmd = m.modelList.Update(msg)
		return m, listCmd
	case viewConversationPicker:
		m.conversationList, listCmd = m.conversationList.Update(msg)
		return m, listCmd
	}

	if !m.loading && m.ui.palette == nil {
		m.textarea, tiCmd = m.textarea.Update(msg)
	}
	m.viewport, vpCmd = m.viewport.Update(msg)

	return m, tea.Batch(tiCmd, vpCmd)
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
		// Without tools an agent chat cannot go on here.
		conversations = slices.DeleteFunc(conversations, func(c Conversation) bool { return c.Agent })
		return conversationsMsg{conversations: conversations}
	}
}

// sendMessage asks the model. The answer's pieces go to the screen as they
// arrive, through the events channel; the command's own message is the whole
// answer.
func (m *chatModel) sendMessage() tea.Cmd {
	apiClient, messages, events := m.apiClient, m.apiMessages, m.events
	ctx, cancel := context.WithCancel(context.Background())
	m.stop = cancel
	ask := func() responseMsg {
		defer cancel()
		text, err := getAnswer(ctx, apiClient, messages, func(s string) { events <- chatTokenMsg(s) })
		return responseMsg{content: text, err: err}
	}
	return func() tea.Msg {
		// The end takes the same way as the pieces, so it cannot overtake them.
		events <- ask()
		return nil
	}
}

// innerWidth is the room inside the screen's own margins.
func (m chatModel) innerWidth() int {
	return max(m.width-appStyle.GetHorizontalFrameSize(), 20)
}

// draw returns a message as it is shown, from the cache when it was drawn
// for this width and theme before.
func (m *chatModel) draw(msg chatMessage, width int) string {
	th := m.ui.theme()
	k := drawnKey{msg.Role, msg.Content, width, th}
	if out, ok := m.drawn[k]; ok {
		return out
	}
	var out string
	switch msg.Role {
	case "user":
		out = drawUser(th, msg.Content, width)
	case "assistant":
		out = drawAnswer(th, msg.Content, width, false)
	case "help":
		out = helpText(th, [][2]string{
			{"@file", "attach a file or a web page"},
			{"/model", "choose a model"},
			{"/history", "browse the saved conversations"},
			{"/new", "start a new conversation"},
			{"/clear", "clear this chat"},
			{"/llama", "show the llama"},
			{"/help", "this help"},
			{"exit", "leave; the conversation is saved (also Esc, Ctrl+C)"},
		}, [][2]string{
			{"Enter", "send"},
			{"Ctrl+J", "new line"},
			{"Ctrl+K", "commands"},
			{"Ctrl+O", "choose a model"},
			{"Ctrl+H", "browse conversations"},
			{"PgUp PgDn", "scroll (also the arrow keys and the wheel)"},
		})
	default:
		out = th.mutedS.Render(ansi.Wrap(clean(msg.Content), width, ""))
	}
	if m.drawn != nil {
		if len(m.drawn) > 400 {
			clear(m.drawn)
		}
		m.drawn[k] = out
	}
	return out
}

func (m *chatModel) updateViewport() {
	if !m.ready {
		return
	}
	atBottom := m.viewport.AtBottom()
	m.viewport.SetHeight(m.viewportHeight())
	width := m.viewport.Width()
	m.spot = nil
	if len(m.messages) == 0 || m.showLlama {
		hint := m.ui.theme().keyHints(width, [2]string{"Ctrl+K", "commands"}, [2]string{"/help", "keys"})
		var art string
		art, m.spot = m.ui.welcomeScreen(width, m.viewport.Height(), hint)
		m.viewport.SetContent(art)
		return
	}
	var parts []string
	for i, msg := range m.messages {
		if msg.Role == "assistant" && msg.Content == "" {
			if live := m.stream[:min(m.shown, len(m.stream))]; i == len(m.messages)-1 && strings.TrimSpace(live) != "" {
				parts = append(parts, drawAnswer(m.ui.theme(), strings.TrimSpace(live), width, m.ui.motion))
			}
			continue
		}
		parts = append(parts, m.draw(msg, width))
	}
	m.viewport.SetContent(strings.Join(parts, "\n\n"))
	if atBottom {
		m.viewport.GotoBottom()
	}
}

// viewportHeight is what the header and the area below leave for the
// transcript.
func (m chatModel) viewportHeight() int {
	return max(m.height-lipgloss.Height(m.headerView())-lipgloss.Height(m.footerView()), 3)
}

func (m chatModel) View() tea.View {
	content, cursor := m.screen()
	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.Cursor = cursor
	v.WindowTitle = "LlamaTerm · " + cleanLine(m.model)
	v.ReportFocus = m.ui.notify
	if m.loading {
		v.ProgressBar = tea.NewProgressBar(tea.ProgressBarIndeterminate, 0)
	}
	if m.ready && m.viewState == viewChat && m.ui.palette == nil && m.spot != nil && m.ui.images.shows() {
		vp := image.Rect(0, 0, m.viewport.Width(), m.viewport.Height()).
			Add(image.Pt(appStyle.GetPaddingLeft(), lipgloss.Height(m.headerView())))
		v.Images = screenImages([]imageSpot{*m.spot}, vp, m.viewport.YOffset())
	}
	return v
}

// headerView is the top line: the name, the model and the role, and the
// server on the right.
func (m chatModel) headerView() string {
	th := m.ui.theme()
	parts := []string{th.mutedS.Render("chat"), cleanLine(m.model)}
	if activeRole != nil {
		parts = append(parts, th.mutedS.Render("role ")+cleanLine(activeRole.Name))
	}
	server := m.baseURL
	if u, err := url.Parse(m.baseURL); err == nil && u.Host != "" {
		server = u.Host
	}
	return m.ui.headerLine(m.innerWidth(), parts, th.faintS.Render(cleanLine(server)))
}

// footerView is everything below the transcript.
func (m chatModel) footerView() string {
	s, _ := m.footer()
	return s
}

func (m chatModel) footer() (string, *tea.Cursor) {
	th := m.ui.theme()
	width := m.innerWidth()
	inner := width - 4
	var b strings.Builder
	var cursor *tea.Cursor
	if m.height >= 16 {
		b.WriteString("\n") // air between the transcript and what is below
	}
	if m.err != nil {
		b.WriteString(clip(th.dangerS.Render(ansi.Wrap("✗ Error: "+clean(m.err.Error()), width, "")), 4) + "\n")
	}
	if m.loading {
		at := m.ui.now.Sub(m.turnStart)
		status := th.strong.Render("Thinking")
		if m.stream != "" {
			status = th.strong.Render("Writing")
		}
		took := th.faintS.Render(fmt.Sprintf("%ds", max(int(at.Seconds()), 0)))
		status += strings.Repeat(" ", max(inner-lipgloss.Width(status)-lipgloss.Width(took), 1)) + took
		light := func(n int) string { return th.travellingLight(n, at, m.ui.motion) }
		b.WriteString(th.pane(paneQuiet, "", status, width, light) + "\n")
		b.WriteString(th.keyHints(width, [2]string{"PgUp/PgDn", "scroll"}, [2]string{"Esc", "stop"}))
		return b.String(), nil
	}
	if c := m.textarea.Cursor(); c != nil {
		c.X += 2
		c.Y += strings.Count(b.String(), "\n") + 1
		cursor = c
	}
	b.WriteString(th.pane(paneInput, "", m.textarea.View(), width, nil) + "\n")
	b.WriteString(th.keyHints(width,
		[2]string{"Enter", "to send"}, [2]string{"Ctrl+K", "commands"}, [2]string{"Ctrl+O", "model"},
		[2]string{"Ctrl+H", "history"}, [2]string{"Ctrl+C", "quit"}, [2]string{"lt chat --agent", "for tools"}))
	return b.String(), cursor
}

// screen is the whole screen as text, and where the cursor is.
func (m chatModel) screen() (string, *tea.Cursor) {
	if !m.ready {
		return "\n  Initializing...", nil
	}
	th := m.ui.theme()
	width := m.innerWidth()

	picker := func(what string, loading bool, l list.Model, hints ...[2]string) string {
		head := m.ui.headerLine(width, []string{th.mutedS.Render(what)}, "")
		body := l.View()
		if loading {
			body = th.mutedS.Render("Loading…")
		}
		return appStyle.Render(head + "\n" + body + "\n" + th.keyHints(width, hints...))
	}
	switch m.viewState {
	case viewModelSelector:
		return picker("choose a model", m.loadingModels, m.modelList,
			[2]string{"Enter", "to select"}, [2]string{"/", "to filter"}, [2]string{"Esc", "to cancel"}), nil
	case viewConversationPicker:
		return picker("conversations", m.loadingConversations, m.conversationList,
			[2]string{"Enter", "to resume"}, [2]string{"n", "for a new one"}, [2]string{"/", "to filter"}, [2]string{"Esc", "to cancel"}), nil
	}

	atBottom := m.viewport.AtBottom()
	m.viewport.SetHeight(m.viewportHeight())
	if atBottom {
		m.viewport.GotoBottom()
	}
	header := m.headerView()
	footer, cursor := m.footer()
	out := appStyle.Render(header + "\n" + m.viewport.View() + "\n" + footer)
	if m.ui.palette != nil {
		return overlay(out, m.ui.palette.view(th, m.width, m.height), m.width, m.height), nil
	}
	if cursor != nil {
		cursor.X += appStyle.GetPaddingLeft()
		cursor.Y += lipgloss.Height(header) + m.viewport.Height()
	}
	return out, cursor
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

	final, err := runChatProgram(model)
	if fm, ok := final.(chatModel); ok {
		model = fm // what is saved is the conversation as it ended
	}

	// Persist session state on exit.
	if sessionName != "" && err == nil {
		if serr := saveSession(sessionName, cfg.Model, model.apiMessages); serr != nil {
			return serr
		}
	}
	return err
}
