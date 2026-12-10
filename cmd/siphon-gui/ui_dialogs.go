package main

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/mustafaberatdemirci/siphon/internal/hook"
	"github.com/mustafaberatdemirci/siphon/internal/queue"
)

// The dialogs of the main window: Add links, Settings, and the questions
// asked before cancelling everything or running the VPN command.

// buildSettings makes the Settings dialog's form and applies the saved
// values to the engine. Each change takes effect right away and is saved.
func (q *queueTab) buildSettings() fyne.CanvasObject {
	prefs, eng := q.prefs, q.eng

	q.folder = widget.NewEntry()
	q.folder.SetText(q.defaultDir())
	q.folder.OnChanged = func(s string) { prefs.SetString(prefOutDir, normalizeDir(s)) }
	browse := widget.NewButtonWithIcon("", theme.FolderOpenIcon(), func() { q.pickFolder(q.folder) })

	q.speed = widget.NewEntry()
	q.speed.SetPlaceHolder("0")
	if v := prefs.Float(prefSpeedLimit); v > 0 {
		q.speed.SetText(strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), "."))
		eng.SetSpeedLimit(int64(v * 1024 * 1024))
	}
	q.speed.OnChanged = func(s string) {
		bps, err := parseSpeedLimit(s)
		if err != nil {
			q.vm.Notify(err.Error())
			return
		}
		eng.SetSpeedLimit(bps)
		prefs.SetFloat(prefSpeedLimit, float64(bps)/(1024*1024))
	}

	// Downloads at once, across sites (MegaBasterd's default is 4 too). A
	// site's own max_concurrent still caps its share. Changing it takes
	// effect right away: raising starts more jobs, lowering lets running
	// ones finish and starts no new ones until fewer run.
	active := widget.NewSelect([]string{"1", "2", "3", "4", "5", "6", "8"}, nil)
	active.SetSelected(fmt.Sprint(eng.MaxActive()))
	active.OnChanged = func(v string) {
		n := 1
		fmt.Sscanf(v, "%d", &n)
		eng.SetMaxActive(n)
		prefs.SetInt(prefMaxActive, n)
	}

	// Connections per file: segmented download. The site ceiling
	// (max_segments) clips it: 1 on pixeldrain, bunkr and cyberfile, 8 on mega. The
	// user choice is the "request", the ceiling the "permission"; picking a
	// number says which sites cap it, and every running row shows the
	// connections its download really got. It reaches running downloads too.
	q.segments = widget.NewSelect([]string{"1", "2", "4", "6", "8"}, nil)
	if n := prefs.IntWithFallback(prefSegments, queue.DefaultSegments); n > 0 {
		q.segments.SetSelected(fmt.Sprint(n))
		eng.SetSegments(n)
	}
	// Wired after the saved value is restored: restoring isn't a choice the
	// user made, so it shouldn't produce a notice.
	q.segments.OnChanged = func(v string) {
		n := 1
		fmt.Sscanf(v, "%d", &n)
		eng.SetSegments(n)
		prefs.SetInt(prefSegments, n)
		q.vm.Notify(segmentsNotice(n, eng.SegmentCeilings()))
	}

	// VPN switch command: runs when mega's per-IP quota runs out
	// (MegaBasterd's "run command on 509"). EMPTY IS NORMAL: a notification
	// arrives, the user switches the VPN from its own app, and the queue
	// notices within ~10 s and goes on.
	q.quotaCmd = widget.NewEntry()
	q.quotaCmd.SetPlaceHolder(T("optional"))
	if saved := prefs.String(prefQuotaCmd); saved != "" {
		q.quotaCmd.SetText(saved)
		eng.SetQuotaCommand(saved)
	}
	q.quotaCmd.OnChanged = func(v string) {
		eng.SetQuotaCommand(v)
		prefs.SetString(prefQuotaCmd, strings.TrimSpace(v))
	}
	test := widget.NewButton(T("Test"), q.tryQuotaCommand)

	// Language: the window is built in one language, so a new choice shows
	// at the next start; Siphon offers to restart right away.
	choices := languageChoices()
	names := make([]string, len(choices))
	for i, c := range choices {
		names[i] = c.name
	}
	languageSel := widget.NewSelect(names, nil)
	saved := language(prefs.String(prefLanguage))
	for _, c := range choices {
		if c.code == saved {
			languageSel.SetSelected(c.name)
		}
	}
	languageSel.OnChanged = func(name string) {
		for _, c := range choices {
			if c.name == name && c.code != language(prefs.String(prefLanguage)) {
				prefs.SetString(prefLanguage, string(c.code))
				q.askRestart()
			}
		}
	}

	watch := widget.NewCheck("", func(on bool) { prefs.SetBool(prefWatchClipboard, on) })
	watch.SetChecked(prefs.BoolWithFallback(prefWatchClipboard, true))
	updates := widget.NewCheck("", func(on bool) { prefs.SetBool(prefCheckUpdates, on) })
	updates.SetChecked(prefs.BoolWithFallback(prefCheckUpdates, true))
	notifyDone := widget.NewCheck("", func(on bool) { prefs.SetBool(prefNotifyDone, on) })
	notifyDone.SetChecked(prefs.BoolWithFallback(prefNotifyDone, true))

	item := func(label string, obj fyne.CanvasObject, hint string) *widget.FormItem {
		return widget.NewFormItem(label, container.New(hintLayout{}, obj, settingHint(hint)))
	}
	return widget.NewForm(
		item(T("Language"), languageSel, T("Shown from the next start; Siphon offers to restart now.")),
		item(T("Download folder"), container.NewBorder(nil, nil, nil, browse, q.folder),
			T("Where new links are saved; the Add dialog can change it.")),
		item(T("Speed limit"), container.NewBorder(nil, nil, nil, widget.NewLabel(T("MB/s")), q.speed),
			T("For all downloads together; 0 or empty is no limit.")),
		item(T("Downloads at once"), active, T("Files downloading at the same time.")),
		item(T("Download hours"), q.hoursSettings(),
			T("Outside these hours nothing starts, and running downloads stop and go on when the hours come. 23:00–07:00 goes past midnight.")),
		item(T("Connections per file"), q.segments,
			T("A site may allow fewer: bunkr, cyberfile and pixeldrain 1. Each row shows what it really gets.")),
		item(T("VPN switch command"), container.NewBorder(nil, nil, nil, test, q.quotaCmd),
			T("For mega's quota, optional: runs when it runs out. Empty: you get a notification and switch the VPN yourself.")),
		item(T("DNS"), q.dnsSetting(),
			T("Who answers the sites' names. A public resolver, asked over HTTPS, gets around a provider sending a site to its block page; a network that cuts the connections themselves needs the proxy below or a VPN. Takes effect after a restart.")),
		item(T("Proxy"), q.proxySetting(),
			T("Only the sites ticked go through it: http://, https://, socks5:// or socks5h:// with host and port, e.g. a VPN app's SOCKS5 port. Takes effect after a restart.")),
		item(T("Archives"), q.unpackSetting(),
			T("A finished zip or tar is unpacked next to itself; 7z, rar and archives in parts need 7-Zip installed, and are unpacked once every part is done. A deleted archive is downloaded again if its link is added again.")),
		item(T("Notify when downloads finish"), notifyDone,
			T("A system notification once nothing is left to download: how many files came, and how many failed.")),
		item(T("Watch the clipboard"), watch,
			T("Links of supported sites you copy anywhere open the Add dialog.")),
		item(T("Browser integration"), q.browserSettings(),
			T("Lets the Siphon extension for Chrome, Edge, Brave and Firefox hand links and downloads to Siphon.")),
		item(T("Check for updates"), updates,
			T("Once a day, asks GitHub for the latest version and says when a newer one is out. Nothing is downloaded.")),
	)
}

// defaultDir is the saved download folder, or the default one.
func (q *queueTab) defaultDir() string {
	if saved := q.prefs.String(prefOutDir); saved != "" {
		return saved
	}
	return defaultOutDir()
}

// pickFolder lets the user choose a folder into entry.
func (q *queueTab) pickFolder(entry *widget.Entry) *dialog.FileDialog {
	d := dialog.NewFolderOpen(func(lu fyne.ListableURI, err error) {
		if err != nil || lu == nil {
			return
		}
		// Path() comes with FORWARD SLASHES; written into the box without
		// normalizing, "Open folder" opens Documents. Details in normalizeDir.
		entry.SetText(normalizeDir(lu.Path()))
	}, q.win)
	d.Show()
	return d
}

// askRestart offers to restart Siphon so a new language shows. Unfinished
// downloads are saved on the way out and continue after.
func (q *queueTab) askRestart() {
	q.askRestartFor(T("Language"), T("The new language shows the next time Siphon starts."),
		T("Siphon shows the new language after a restart. Unfinished downloads are saved and continue."))
}

// askRestartFor offers a restart for a setting that takes effect at start:
// later is said when Siphon can't restart itself, now when it can.
func (q *queueTab) askRestartFor(title, later, now string) {
	if q.restart == nil {
		showInfo(title, later, q.win)
		return
	}
	l := widget.NewLabel(now)
	l.Wrapping = fyne.TextWrapWord
	d := dialog.NewCustomConfirm(title, T("Restart now"), T("Later"), l, func(now bool) {
		if now {
			q.restart()
		}
	}, q.win)
	d.Resize(fyne.NewSize(460, 0))
	d.Show()
}

// showInfo is dialog.ShowInformation with its button in the window's
// language (Fyne words its own after the system's).
func showInfo(title, message string, win fyne.Window) {
	l := widget.NewLabel(message)
	l.Wrapping = fyne.TextWrapWord
	d := dialog.NewCustom(title, T("OK"), l, win)
	d.Resize(fyne.NewSize(480, 0))
	d.Show()
}

// settingHint is the line under a setting that says what it does. A
// form's own hint text is one line that never wraps: the longest of them
// made the dialog 900 pixels wide (more in Turkish and German), wider than
// a window that isn't maximized.
func settingHint(text string) fyne.CanvasObject {
	hint := widget.NewRichText(&widget.TextSegment{Text: text, Style: widget.RichTextStyle{
		ColorName: theme.ColorNamePlaceHolder,
		SizeName:  theme.SizeNameCaptionText,
	}})
	hint.Wrapping = fyne.TextWrapWord
	return hint
}

// hintLayout puts a setting's hint right under it. In a VBox the box's
// spacing and the hint's own padding left it nearer the next setting than
// its own.
type hintLayout struct{}

// hintPull is how far the hint is moved up, into its own top padding.
func hintPull() float32 { return theme.InnerPadding() }

func (hintLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	top := objs[0].MinSize().Height
	objs[0].Move(fyne.NewPos(0, 0))
	objs[0].Resize(fyne.NewSize(size.Width, top))
	y := top - hintPull()
	objs[1].Move(fyne.NewPos(0, y))
	objs[1].Resize(fyne.NewSize(size.Width, size.Height-y))
}

func (hintLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	a, b := objs[0].MinSize(), objs[1].MinSize()
	return fyne.NewSize(max(a.Width, b.Width), a.Height+b.Height-hintPull())
}

// Settings dialog size: as wide as reads well, as tall as the settings need,
// and never larger than the window (with a margin), the rest scrolled.
const (
	settingsWidth  = 720
	settingsHeight = 760
	dialogMargin   = 48
)

// settingsSize is the Settings dialog's size in a window of size win.
func settingsSize(win fyne.Size) fyne.Size {
	return fyne.NewSize(
		min(settingsWidth, win.Width-dialogMargin),
		min(settingsHeight, win.Height-dialogMargin))
}

func (q *queueTab) showSettings() {
	q.folder.SetText(q.defaultDir()) // the Add dialog may have changed it
	// Scrolled: in a window that isn't maximized the settings don't fit,
	// and the dialog used to grow past the window, its last rows under
	// the Close button.
	scroll := container.NewVScroll(q.settings)
	d := dialog.NewCustom(T("Settings"), T("Close"), scroll, q.win)
	d.Resize(settingsSize(q.win.Canvas().Size()))
	// DNS and Proxy take effect at start: the restart is offered once, as
	// the dialog closes, not at every key pressed in the proxy's box.
	before := networkSnapshot(q.prefs)
	d.SetOnClosed(func() {
		if networkSnapshot(q.prefs) != before {
			q.askRestartFor(T("DNS and proxy"), T("The new DNS and proxy are used the next time Siphon starts."),
				T("Siphon uses the new DNS and proxy after a restart. Unfinished downloads are saved and continue."))
		}
	})
	d.Show()
}

// showAddDialog asks for links and the folder they go to. extra is added
// to the box (a paste); links that couldn't be added last time are there
// already.
func (q *queueTab) showAddDialog(extra string) {
	entry := widget.NewMultiLineEntry()
	entry.Wrapping = fyne.TextWrapOff
	entry.SetMinRowsVisible(8)
	entry.SetPlaceHolder(T("One link per line: mega, gofile, mediafire, pixeldrain, bunkr, cyberdrop, cyberfile,\n" +
		"Google Drive, Dropbox, any direct file link, and video or gallery pages if yt-dlp / gallery-dl is installed"))
	entry.SetText(strings.TrimSpace(strings.Join([]string{q.pending, strings.TrimSpace(extra)}, "\n")))
	folder := widget.NewEntry()
	folder.SetText(q.defaultDir())
	browse := widget.NewButtonWithIcon("", theme.FolderOpenIcon(), func() { q.pickFolder(folder) })
	content := container.NewBorder(nil,
		container.NewBorder(nil, nil, widget.NewLabel(T("Save to")), browse, folder),
		nil, nil, entry)
	q.addEntry = entry
	d := dialog.NewCustomConfirm(T("Add links"), T("Add"), T("Cancel"), content, func(ok bool) {
		q.addEntry = nil
		if ok {
			q.addLinks(entry.Text, folder.Text)
		}
	}, q.win)
	d.Resize(fyne.NewSize(760, 0))
	d.Show()
	q.win.Canvas().Focus(entry)
}

// receiveLinks puts links from outside (the browser, the clipboard, a launch
// with links) into the Add dialog, the open one or a new one, and brings the
// window up. Nothing is queued before the user presses Add. UI thread only.
func (q *queueTab) receiveLinks(links []string) {
	if len(links) == 0 {
		return
	}
	q.win.Show()
	q.win.RequestFocus()
	if q.addEntry == nil {
		q.showAddDialog(strings.Join(links, "\n"))
		return
	}
	have := map[string]bool{}
	for _, l := range parseLinks(q.addEntry.Text) {
		have[l] = true
	}
	var add []string
	for _, l := range links {
		if !have[l] {
			have[l] = true
			add = append(add, l)
		}
	}
	if len(add) == 0 {
		return
	}
	text := strings.TrimRight(q.addEntry.Text, "\n")
	if text != "" {
		text += "\n"
	}
	q.addEntry.SetText(text + strings.Join(add, "\n"))
}

// addLinks resolves the links in the background and adds their files to
// the queue, saving to dir (which becomes the default folder). Resolution
// needs the network; it runs in a goroutine so it doesn't lock the UI. The
// Add button stops it meanwhile, and more links can be added in parallel.
func (q *queueTab) addLinks(text, dir string) {
	urls := parseLinks(text)
	if len(urls) == 0 {
		showInfo(T("No links"), T("Paste at least one link first. One link per line."), q.win)
		return
	}
	outDir := normalizeDir(dir)
	if outDir == "" {
		q.pending = text
		showInfo(T("No folder"), T("Choose a folder to save to."), q.win)
		return
	}
	q.prefs.SetString(prefOutDir, outDir)
	q.pending = ""
	q.startAdding()
	ctx := q.addCtx
	q.vm.Notify(Tf("Resolving links: %d...", len(urls)))

	go func() {
		added, errs, failed := q.resolveLinks(ctx, urls, outDir)
		q.vm.Replace(q.eng.Jobs())
		var msg string
		if ctx.Err() != nil {
			msg = Tf("Stopped adding. Files added: %d; links not added: %d (Add links opens with them).", added, len(failed))
		} else {
			msg = addSummary(added, errs)
			if len(failed) > 0 {
				msg += " " + T("(Add links opens with them.)")
			}
		}
		q.vm.Notify(msg)
		q.do(func() {
			q.doneAdding()
			// Links that couldn't be added wait in the Add dialog; the user
			// fixes and retries them without copying.
			q.pending = strings.TrimSpace(strings.Join(append([]string{q.pending}, failed...), "\n"))
			q.render()
		})
	}()
}

// resolveLinks adds each link's files to the queue and says what happened.
// Once ctx ends (the user stopped it) the links not added yet are failed
// ones too, kept for the next Add dialog, but not errors.
func (q *queueTab) resolveLinks(ctx context.Context, urls []string, outDir string) (added int, errs, failed []string) {
	for i, u := range urls {
		if ctx.Err() != nil {
			failed = append(failed, urls[i:]...)
			break
		}
		n, err := q.eng.Add(ctx, u, outDir)
		added += n
		switch {
		case err != nil && ctx.Err() != nil:
			failed = append(failed, u)
		case err != nil:
			errs = append(errs, firstLine(err.Error()))
			failed = append(failed, u)
		case n == 0:
			// Resolution finished without error but no files came out: an
			// empty folder or every file was skipped. "0 files added"
			// doesn't say why.
			errs = append(errs, Tf("no files to download found: %s", u))
			failed = append(failed, u)
		}
	}
	return added, errs, failed
}

// addSummary is the one-line result of Add.
func addSummary(added int, errs []string) string {
	switch {
	case len(errs) > 0 && added == 0:
		return Tf("Could not add: %s", strings.Join(errs, " | "))
	case len(errs) > 0:
		return Tf("Files added: %d. Links that could not be added (%d): %s", added, len(errs), strings.Join(errs, " | "))
	default:
		return Tf("Files added to the queue: %d.", added)
	}
}

// confirmCancelAll asks before emptying the queue of every unfinished job.
// Deleting the partial files is offered, checked: cancelling a download
// normally means throwing away what it left behind. Unchecked, the files stay
// and adding the same link later continues where it stopped.
func (q *queueTab) confirmCancelAll() {
	n, partial := q.vm.Unfinished()
	if n == 0 {
		q.vm.Notify(T("Nothing to cancel: every download in the list is finished."))
		return
	}
	msg := widget.NewLabel(Tf("Stop and remove the unfinished downloads (%d) from the queue?\nFinished files are not touched.", n))
	msg.Wrapping = fyne.TextWrapWord
	wipe := widget.NewCheck(Tf("Also delete the partially downloaded files (%s)", humanBytes(partial)), nil)
	wipe.SetChecked(true)
	content := container.NewVBox(msg)
	if partial > 0 {
		content.Add(wipe)
	}
	d := dialog.NewCustomConfirm(T("Cancel all"), T("Cancel all"), T("Back"), content, func(ok bool) {
		if !ok {
			return
		}
		deleted := wipe.Checked
		canceled := q.eng.CancelAll(deleted)
		q.vm.Replace(q.eng.Jobs())
		q.render()
		switch {
		case partial > 0 && deleted:
			q.vm.Notify(Tf("Downloads canceled: %d. Partial files deleted.", canceled))
		case partial > 0:
			q.vm.Notify(Tf("Downloads canceled: %d. Partial files kept; add the same link to continue.", canceled))
		default:
			q.vm.Notify(Tf("Downloads canceled: %d.", canceled))
		}
	}, q.win)
	d.Show()
}

// tryQuotaCommand runs the command in the box now and shows the result: the
// user sees the command is right without waiting for the quota to run out.
func (q *queueTab) tryQuotaCommand() {
	line := strings.TrimSpace(q.quotaCmd.Text)
	if line == "" {
		showInfo(T("No command"),
			T("This box is optional. If you leave it empty you get a notification when the quota runs out; you switch the VPN from its own app and downloads resume by themselves.\n\n"+
				"If you fill it in, Siphon runs this command for you when the quota runs out. It depends on which VPN you use; e.g. NordVPN:")+
				"\n\"C:\\Program Files\\NordVPN\\NordVPN.exe\" -c",
			q.win)
		return
	}
	q.vm.Notify(Tf("Testing the command: %s", line))
	go func() {
		start := time.Now()
		out, err := hook.Run(context.Background(), line, 0)
		took := time.Since(start).Round(time.Second)
		fyne.Do(func() {
			switch {
			case err != nil && out != "":
				showInfo(T("Command failed"), err.Error()+"\n\n"+out, q.win)
				q.vm.Notify(Tf("Command failed: %s", firstLine(err.Error())))
			case err != nil:
				showInfo(T("Command failed"), err.Error(), q.win)
				q.vm.Notify(Tf("Command failed: %s", firstLine(err.Error())))
			default:
				msg := Tf("The command finished in %s.", took)
				if out != "" {
					msg += "\n\n" + T("Output:") + "\n" + out
				}
				showInfo(T("Command ran"), msg, q.win)
				q.vm.Notify(Tf("Command ran (%s).", took))
			}
		})
	}()
}

// showAbout names the program, its version and where it lives.
func (q *queueTab) showAbout() {
	title := widget.NewLabelWithStyle("Siphon "+version, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	desc := widget.NewLabel(T("A fast, single-file downloader for mega.nz, gofile, mediafire, pixeldrain, bunkr, cyberdrop, cyberfile, Google Drive, Dropbox and direct links."))
	desc.Wrapping = fyne.TextWrapWord
	content := container.NewVBox(title, desc)
	if u, err := url.Parse("https://github.com/mustafaberatdemirci/siphon"); err == nil {
		content.Add(widget.NewHyperlink("github.com/mustafaberatdemirci/siphon", u))
	}
	content.Add(widget.NewLabel(T("MIT License")))
	d := dialog.NewCustom(T("About Siphon"), T("Close"), content, q.win)
	d.Resize(fyne.NewSize(460, 0))
	d.Show()
}
