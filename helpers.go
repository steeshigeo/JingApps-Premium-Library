package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"image/png"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"howett.net/plist"
)

const (
	injectDylibPath        = "/Users/frans/projects/JingApps-Premium-Library/cyan_inject/libCoreCachef197f5.dylib"
	injectDylibNoBlockPath = "/Users/frans/projects/JingApps-Premium-Library/cyan_inject/libCoreCache119298.dylib"
)

type BotConfig struct {
	ResetDefault  bool   `json:"reset_default"`
	SendTarget    string `json:"send_target"`
	InjectDylib   bool   `json:"inject_dylib"`
	InjectNoBlock bool   `json:"inject_no_block"`
}

var (
	botConfig      BotConfig
	botConfigMutex sync.RWMutex
)

const botConfigFile = "bot_config.json"

func LoadBotConfig() {
	botConfigMutex.Lock()
	defer botConfigMutex.Unlock()

	data, err := os.ReadFile(botConfigFile)
	if err != nil {
		botConfig = BotConfig{ResetDefault: false, SendTarget: "group"}
		return
	}
	_ = json.Unmarshal(data, &botConfig)
	if botConfig.SendTarget != "direct" {
		botConfig.SendTarget = "group"
	}
}

func IsResetDefaultEnabled() bool {
	botConfigMutex.RLock()
	defer botConfigMutex.RUnlock()
	return botConfig.ResetDefault
}

func SetResetDefaultEnabled(enabled bool) {
	botConfigMutex.Lock()
	botConfig.ResetDefault = enabled
	if botConfig.SendTarget == "" {
		botConfig.SendTarget = "group"
	}
	data, _ := json.MarshalIndent(botConfig, "", "  ")
	_ = os.WriteFile(botConfigFile, data, 0644)
	botConfigMutex.Unlock()
}

func GetSendTarget() string {
	botConfigMutex.RLock()
	defer botConfigMutex.RUnlock()
	if botConfig.SendTarget == "direct" {
		return "direct"
	}
	return "group"
}

func GetSendTargetLabel() string {
	if GetSendTarget() == "direct" {
		return "Send to Direct"
	}
	return "Send to Grup Topic"
}

func SetSendTarget(target string) {
	botConfigMutex.Lock()
	if target == "direct" {
		botConfig.SendTarget = "direct"
	} else {
		botConfig.SendTarget = "group"
	}
	data, _ := json.MarshalIndent(botConfig, "", "  ")
	_ = os.WriteFile(botConfigFile, data, 0644)
	botConfigMutex.Unlock()
}

func downloadFile(url string, filepath string) error {
	client := &http.Client{Timeout: 30 * time.Second}
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)")

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("server merespons dengan status: %s", resp.Status)
	}

	out, err := os.Create(filepath)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, resp.Body)
	return err
}

type InfoPlistData struct {
	BundleName       string `plist:"CFBundleDisplayName"`
	FallbackName     string `plist:"CFBundleName"`
	ExecutableName   string `plist:"CFBundleExecutable"`
	BundleID         string `plist:"CFBundleIdentifier"`
	Version          string `plist:"CFBundleShortVersionString"`
	MinimumOSVersion string `plist:"MinimumOSVersion"`
}

type ITunesResponse struct {
	Results []struct {
		TrackName        string   `json:"trackName"`
		TrackViewURL     string   `json:"trackViewUrl"`
		ArtworkURL       string   `json:"artworkUrl100"`
		PrimaryGenreName string   `json:"primaryGenreName"`
		Genres           []string `json:"genres"`
	} `json:"results"`
}

type AppMetadata struct {
	AppName       string
	BundleID      string
	Version       string
	UpdatedTo     string
	MinIOS        string
	Category      string
	IsPatched     bool
	Modifier      string
	ModifiedBy    string
	Tweaker       string
	Note          string
	AppStoreURL   string
	ArtworkURL    string
	CustomName    string
	FinalFileName string
}

// CleanDefaultAppName menghapus subjudul App Store setelah ":" (misal "Airbrush: Face & Photo Editor" -> "Airbrush")
// serta embel-embel modder seperti " - KamoHacks".
func CleanDefaultAppName(name string) string {
	clean := strings.TrimSpace(name)
	if idx := strings.Index(clean, ":"); idx > 0 {
		clean = strings.TrimSpace(clean[:idx])
	}
	if idx := strings.Index(clean, " - "); idx > 0 {
		clean = strings.TrimSpace(clean[:idx])
	}
	if idx := strings.Index(clean, " ["); idx > 0 {
		clean = strings.TrimSpace(clean[:idx])
	}
	return clean
}

func sanitizeFilename(s string) string {
	var builder strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			builder.WriteRune(r)
		} else {
			builder.WriteRune('_')
		}
	}
	result := builder.String()
	for strings.Contains(result, "__") {
		result = strings.ReplaceAll(result, "__", "_")
	}
	return strings.Trim(result, "_")
}

func generateDefaultFileName(appName, version, modifier, customName string) string {
	var parts []string

	cleanApp := sanitizeFilename(appName)
	if cleanApp != "" {
		parts = append(parts, cleanApp)
	}

	cleanVer := sanitizeFilename(version)
	if cleanVer != "" {
		parts = append(parts, cleanVer)
	}

	cleanMod := sanitizeFilename(modifier)
	if cleanMod != "" {
		parts = append(parts, cleanMod)
	}

	cleanName := sanitizeFilename(customName)
	if cleanName != "" {
		parts = append(parts, cleanName)
	}

	if len(parts) == 0 {
		return "downloaded_app.ipa"
	}

	return strings.Join(parts, "_") + ".ipa"
}

func FetchAppStoreData(bundleID string) (appStoreURL string, artworkURL string, trackName string, category string) {
	if strings.TrimSpace(bundleID) == "" {
		return "", "", "", ""
	}

	client := http.Client{Timeout: 8 * time.Second}
	countries := []string{"us", "id"}

	for _, country := range countries {
		lookupURL := fmt.Sprintf("https://itunes.apple.com/lookup?bundleId=%s&country=%s", bundleID, country)
		if resp, err := client.Get(lookupURL); err == nil {
			var result ITunesResponse
			if json.NewDecoder(resp.Body).Decode(&result) == nil && len(result.Results) > 0 {
				resp.Body.Close()
				res := result.Results[0]

				cat := res.PrimaryGenreName
				if cat == "" && len(res.Genres) > 0 {
					cat = res.Genres[0]
				}

				return res.TrackViewURL, res.ArtworkURL, res.TrackName, cat
			}
			resp.Body.Close()
		}
	}

	return "", "", "", ""
}

func parseCaptionOptions(userCaption string) (modified string, modifiedBy string, isPatched bool, note string, tweaker string, customName string) {
	if strings.TrimSpace(userCaption) == "" {
		return "", "", false, "", "", ""
	}

	lines := strings.Split(userCaption, "\n")
	var modifiedLines []string
	var noteLines []string
	inNote := false

	for _, line := range lines {
		if inNote {
			noteLines = append(noteLines, line)
			continue
		}

		trimmed := strings.TrimSpace(line)
		lower := strings.ToLower(trimmed)

		if lower == "patched" || lower == "- patched" || lower == "• patched" {
			isPatched = true
		} else if strings.HasPrefix(lower, "name:") || strings.HasPrefix(lower, "name :") {
			idx := strings.Index(line, ":")
			if idx != -1 {
				customName = strings.TrimSpace(line[idx+1:])
			}
		} else if strings.HasPrefix(lower, "note:") || strings.HasPrefix(lower, "note :") {
			inNote = true
			idx := strings.Index(line, ":")
			if idx != -1 {
				firstLine := strings.TrimSpace(line[idx+1:])
				if firstLine != "" {
					noteLines = append(noteLines, firstLine)
				}
			}
		} else if strings.HasPrefix(lower, "tweaked by:") || strings.HasPrefix(lower, "tweaked by :") || strings.HasPrefix(lower, "tweaker:") {
			idx := strings.Index(line, ":")
			if idx != -1 {
				tweaker = strings.TrimSpace(line[idx+1:])
			}
		} else if strings.HasPrefix(lower, "modified by:") || strings.HasPrefix(lower, "modified by :") || strings.HasPrefix(lower, "modded by:") || strings.HasPrefix(lower, "modded by :") {
			idx := strings.Index(line, ":")
			if idx != -1 {
				modifiedBy = strings.TrimSpace(line[idx+1:])
			}
		} else if strings.HasPrefix(lower, "modified:") || strings.HasPrefix(lower, "modifier:") {
			idx := strings.Index(line, ":")
			if idx != -1 {
				modifiedLines = append(modifiedLines, strings.TrimSpace(line[idx+1:]))
			}
		} else {
			if trimmed != "" {
				modifiedLines = append(modifiedLines, trimmed)
			}
		}
	}

	modified = strings.Join(modifiedLines, ", ")
	note = strings.Join(noteLines, "\n")
	return modified, modifiedBy, isPatched, note, tweaker, customName
}

func ExtractIPAMetadata(ipaPath string, userCaption string) (AppMetadata, error) {
	r, err := zip.OpenReader(ipaPath)
	if err != nil {
		return AppMetadata{}, err
	}
	defer r.Close()

	var plistFile *zip.File
	for _, f := range r.File {
		name := strings.ToLower(f.Name)
		if strings.HasPrefix(name, "payload/") && strings.HasSuffix(name, ".app/info.plist") {
			plistFile = f
			break
		}
	}

	if plistFile == nil {
		return AppMetadata{}, fmt.Errorf("Info.plist tidak ditemukan")
	}

	rc, err := plistFile.Open()
	if err != nil {
		return AppMetadata{}, err
	}
	defer rc.Close()

	buf, err := io.ReadAll(rc)
	if err != nil {
		return AppMetadata{}, err
	}

	var parsedPlist InfoPlistData
	decoder := plist.NewDecoder(bytes.NewReader(buf))
	if err := decoder.Decode(&parsedPlist); err != nil {
		return AppMetadata{}, err
	}

	appStoreURL, artworkURL, storeAppName, category := FetchAppStoreData(parsedPlist.BundleID)

	appName := storeAppName
	if appName == "" {
		appName = parsedPlist.BundleName
	}
	if appName == "" {
		appName = parsedPlist.FallbackName
	}
	if appName == "" {
		appName = parsedPlist.ExecutableName
	}
	if appName == "" {
		appName = strings.TrimSuffix(filepath.Base(ipaPath), filepath.Ext(ipaPath))
	}

	if category == "" {
		category = "Utilities"
	}

	modifiedText, modifiedByText, isPatched, noteText, tweakerText, customName := parseCaptionOptions(userCaption)
	finalFileName := generateDefaultFileName(appName, parsedPlist.Version, modifiedText, customName)

	meta := AppMetadata{
		AppName:       appName,
		BundleID:      parsedPlist.BundleID,
		Version:       parsedPlist.Version,
		UpdatedTo:     parsedPlist.Version,
		MinIOS:        parsedPlist.MinimumOSVersion,
		Category:      category,
		IsPatched:     isPatched,
		Modifier:      modifiedText,
		ModifiedBy:    modifiedByText,
		Tweaker:       tweakerText,
		Note:          noteText,
		AppStoreURL:   appStoreURL,
		ArtworkURL:    artworkURL,
		CustomName:    customName,
		FinalFileName: finalFileName,
	}

	return meta, nil
}

func getPNGDimensions(pngPath string) (int, int) {
	f, err := os.Open(pngPath)
	if err != nil {
		return 0, 0
	}
	defer f.Close()

	cfg, err := png.DecodeConfig(f)
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func collectPlistIconPrefixes(plistMap map[string]interface{}) []string {
	var prefixes []string
	addPrefix := func(v interface{}) {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			prefixes = append(prefixes, strings.TrimSuffix(strings.ToLower(s), ".png"))
		}
	}
	extractFromDict := func(dictKey string) {
		iconsDict, ok := plistMap[dictKey].(map[string]interface{})
		if !ok {
			return
		}
		primaryIcon, ok := iconsDict["CFBundlePrimaryIcon"].(map[string]interface{})
		if !ok {
			return
		}
		if files, ok := primaryIcon["CFBundleIconFiles"].([]interface{}); ok {
			for _, item := range files {
				addPrefix(item)
			}
		} else if filesStr, ok := primaryIcon["CFBundleIconFiles"].([]string); ok {
			for _, item := range filesStr {
				addPrefix(item)
			}
		}
	}

	extractFromDict("CFBundleIcons")
	extractFromDict("CFBundleIcons~ipad")

	if legacyFiles, ok := plistMap["CFBundleIconFiles"].([]interface{}); ok {
		for _, item := range filesToSlice(legacyFiles) {
			addPrefix(item)
		}
	}
	if legacyIcon, ok := plistMap["CFBundleIconFile"].(string); ok {
		addPrefix(legacyIcon)
	}

	return prefixes
}

func filesToSlice(items []interface{}) []interface{} {
	return items
}

// isModderInjectedIconFile mendeteksi file ikon tambahan milik modder (seperti icon.png, icon@2x.png, icon@3x.png, atau prefix non-AppIcon di plist) untuk dihapus.
func isModderInjectedIconFile(lowerName string, plistPrefixes []string) bool {
	if !strings.HasSuffix(lowerName, ".png") || strings.HasPrefix(lowerName, "appicon") {
		return false
	}

	base := strings.TrimSuffix(lowerName, ".png")
	if base == "icon" ||
		strings.HasPrefix(base, "icon@") ||
		strings.HasPrefix(base, "icon~") ||
		strings.HasPrefix(base, "icon-") ||
		strings.HasPrefix(base, "icon_") {
		return true
	}

	for _, prefix := range plistPrefixes {
		if prefix != "" && !strings.HasPrefix(prefix, "appicon") && strings.HasPrefix(base, prefix) {
			return true
		}
	}

	return false
}

// ResetIPAToDefault membongkar file IPA, membuka kunci permission read-only,
// mengembalikan CFBundleDisplayName & CFBundleName di Info.plist,
// menghapus ikon suntikan modder (icon*.png), dan menimpa AppIcon bawaan dengan ikon bersih App Store.
func ResetIPAToDefault(ipaPath string, meta AppMetadata) error {
	tempDir, err := os.MkdirTemp("./downloads", "reset_ipa_*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempDir)

	if err := exec.Command("unzip", "-q", ipaPath, "-d", tempDir).Run(); err != nil {
		return fmt.Errorf("gagal unzip IPA: %w", err)
	}

	// Buka izin tulis seluruh file hasil unzip karena file di dalam .ipa sering berstatus read-only (0444)
	_ = exec.Command("chmod", "-R", "u+rwX", tempDir).Run()

	payloadDir := filepath.Join(tempDir, "Payload")
	entries, err := os.ReadDir(payloadDir)
	if err != nil {
		return fmt.Errorf("folder Payload tidak ditemukan: %w", err)
	}

	var appBundleDir string
	for _, entry := range entries {
		if entry.IsDir() && strings.HasSuffix(strings.ToLower(entry.Name()), ".app") {
			appBundleDir = filepath.Join(payloadDir, entry.Name())
			break
		}
	}
	if appBundleDir == "" {
		return fmt.Errorf("direktori .app tidak ditemukan di dalam Payload")
	}

	infoPlistPath := filepath.Join(appBundleDir, "Info.plist")
	plistBytes, err := os.ReadFile(infoPlistPath)
	if err != nil {
		return fmt.Errorf("gagal membaca Info.plist: %w", err)
	}

	var plistMap map[string]interface{}
	if _, err := plist.Unmarshal(plistBytes, &plistMap); err != nil {
		return fmt.Errorf("gagal parse Info.plist: %w", err)
	}

	// 1. Reset nama aplikasi di Info.plist ke nama default
	defaultName := CleanDefaultAppName(meta.AppName)
	if defaultName == "" {
		if execName, ok := plistMap["CFBundleExecutable"].(string); ok && execName != "" {
			defaultName = execName
		}
	}
	if defaultName != "" {
		plistMap["CFBundleDisplayName"] = defaultName
		plistMap["CFBundleName"] = defaultName
	}

	// 2. Unduh ikon resmi resolusi tinggi dari App Store, hapus ikon modder, & timpa AppIcon bawaan
	if meta.ArtworkURL != "" {
		candidateURLs := []string{
			strings.Replace(meta.ArtworkURL, "100x100bb", "1024x1024bb", 1),
			strings.Replace(meta.ArtworkURL, "100x100bb", "512x512bb", 1),
			meta.ArtworkURL,
		}

		cleanIconRaw := filepath.Join(tempDir, "clean_store_icon_raw.jpg")
		cleanIconPNG := filepath.Join(tempDir, "clean_store_icon.png")

		downloaded := false
		for _, u := range candidateURLs {
			if err := downloadFile(u, cleanIconRaw); err == nil {
				if info, stErr := os.Stat(cleanIconRaw); stErr == nil && info.Size() > 500 {
					downloaded = true
					break
				}
			}
		}

		if !downloaded {
			return fmt.Errorf("gagal mengunduh ikon bersih App Store")
		}

		if err := exec.Command("sips", "-s", "format", "png", cleanIconRaw, "--out", cleanIconPNG).Run(); err != nil {
			return fmt.Errorf("gagal konversi ikon ke PNG: %w", err)
		}

		plistPrefixes := collectPlistIconPrefixes(plistMap)
		appFiles, _ := os.ReadDir(appBundleDir)
		deletedCount := 0
		replacedCount := 0

		for _, f := range appFiles {
			if f.IsDir() {
				continue
			}
			lowerName := strings.ToLower(f.Name())
			targetIcon := filepath.Join(appBundleDir, f.Name())

			// Hapus ikon tambahan yang disuntikkan modder (icon.png, icon@2x.png, icon@3x.png, dll)
			if isModderInjectedIconFile(lowerName, plistPrefixes) {
				if err := os.Remove(targetIcon); err == nil {
					deletedCount++
				}
				continue
			}

			// Timpa seluruh file AppIcon*.png bawaan dengan ikon bersih App Store sesuai dimensi aslinya
			if strings.HasSuffix(lowerName, ".png") && strings.HasPrefix(lowerName, "appicon") {
				w, h := getPNGDimensions(targetIcon)
				if w <= 0 || h <= 0 {
					w, h = 180, 180
				}
				_ = os.Remove(targetIcon)
				if err := exec.Command("sips", "-z", strconv.Itoa(h), strconv.Itoa(w), cleanIconPNG, "--out", targetIcon).Run(); err == nil {
					replacedCount++
				}
			}
		}

		// Pastikan file standar AppIcon60x60 & AppIcon76x76 tersedia untuk referensi Info.plist
		stdIcons := map[string]int{
			"AppIcon60x60@2x.png":      120,
			"AppIcon60x60@3x.png":      180,
			"AppIcon76x76@2x~ipad.png": 152,
		}
		for iconName, size := range stdIcons {
			dst := filepath.Join(appBundleDir, iconName)
			_ = os.Remove(dst)
			_ = exec.Command("sips", "-z", strconv.Itoa(size), strconv.Itoa(size), cleanIconPNG, "--out", dst).Run()
		}

		delete(plistMap, "CFBundleIconName")
		delete(plistMap, "CFBundleIconFile")
		delete(plistMap, "CFBundleIconFiles")

		plistMap["CFBundleIcons"] = map[string]interface{}{
			"CFBundlePrimaryIcon": map[string]interface{}{
				"CFBundleIconFiles": []string{"AppIcon60x60"},
			},
		}
		plistMap["CFBundleIcons~ipad"] = map[string]interface{}{
			"CFBundlePrimaryIcon": map[string]interface{}{
				"CFBundleIconFiles": []string{"AppIcon60x60", "AppIcon76x76"},
			},
		}

		log.Printf("🎨 [RESET] %d ikon modder dihapus & %d AppIcon diganti bersih di %s", deletedCount, replacedCount, filepath.Base(appBundleDir))
	}

	// Simpan ulang Info.plist dalam format Binary Plist standar iOS
	updatedPlistBytes, err := plist.Marshal(plistMap, plist.BinaryFormat)
	if err != nil {
		return fmt.Errorf("gagal encode Info.plist: %w", err)
	}
	_ = os.Remove(infoPlistPath)
	if err := os.WriteFile(infoPlistPath, updatedPlistBytes, 0644); err != nil {
		return fmt.Errorf("gagal menulis Info.plist: %w", err)
	}

	// 3. Kemas ulang menjadi file .ipa baru
	repackedIPA := filepath.Join(tempDir, "repacked.ipa")
	payloadPath := filepath.Join(tempDir, "Payload")
	dittoCmd := exec.Command("ditto", "-c", "-k", "--keepParent", payloadPath, repackedIPA)
	if err := dittoCmd.Run(); err != nil {
		return fmt.Errorf("gagal repack IPA: %w", err)
	}

	if err := os.Remove(ipaPath); err != nil {
		return err
	}
	return os.Rename(repackedIPA, ipaPath)
}

func ExtractIPAIcon(ipaPath, outputDir string) (string, error) {
	r, err := zip.OpenReader(ipaPath)
	if err != nil {
		return "", err
	}
	defer r.Close()

	var iconFile *zip.File
	bestScore := -1

	for _, f := range r.File {
		name := strings.ToLower(f.Name)
		if !strings.HasPrefix(name, "payload/") || !strings.HasSuffix(name, ".png") {
			continue
		}
		if !strings.Contains(name, "appicon") && !strings.Contains(name, "icon") {
			continue
		}

		score := 1
		if strings.Contains(name, "appicon") {
			score += 10
		}
		if strings.Contains(name, "@3x") || strings.Contains(name, "1024") || strings.Contains(name, "512") {
			score += 20
		} else if strings.Contains(name, "83.5x83.5@2x") || strings.Contains(name, "76x76@2x") {
			score += 15
		} else if strings.Contains(name, "60x60@2x") || strings.Contains(name, "@2x") {
			score += 10
		}

		if score > bestScore {
			bestScore = score
			iconFile = f
		}
	}

	if iconFile == nil {
		return "", fmt.Errorf("AppIcon tidak ditemukan di dalam IPA")
	}

	rc, err := iconFile.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()

	rawIconPath := filepath.Join(outputDir, "raw_"+filepath.Base(iconFile.Name))
	outFile, err := os.Create(rawIconPath)
	if err != nil {
		return "", err
	}
	_, copyErr := io.Copy(outFile, rc)
	outFile.Close()
	if copyErr != nil {
		os.Remove(rawIconPath)
		return "", copyErr
	}

	jpgOutputPath := filepath.Join(outputDir, "thumb_"+strings.TrimSuffix(filepath.Base(iconFile.Name), filepath.Ext(iconFile.Name))+".jpg")
	cmd := exec.Command("sips", "-s", "format", "jpeg", "-s", "formatOptions", "95", "-Z", "320", rawIconPath, "--out", jpgOutputPath)
	if err := cmd.Run(); err == nil {
		os.Remove(rawIconPath)
		return jpgOutputPath, nil
	}

	return rawIconPath, nil
}

func GetAppIconThumbnail(meta AppMetadata, ipaPath, outputDir string) string {
	// Prioritas 1: Ambil ikon resolusi tinggi dari App Store lalu resize presisi ke 320x320px (batas maksimal Telegram thumbnail)
	if meta.ArtworkURL != "" {
		rawStoreIcon := filepath.Join(outputDir, "raw_appstore_"+sanitizeFilename(meta.BundleID)+".jpg")
		jpgStoreIcon := filepath.Join(outputDir, "thumb_appstore_"+sanitizeFilename(meta.BundleID)+".jpg")

		candidateURLs := []string{
			strings.Replace(meta.ArtworkURL, "100x100bb", "512x512bb", 1),
			strings.Replace(meta.ArtworkURL, "100x100bb", "1024x1024bb", 1),
			meta.ArtworkURL,
		}

		for _, u := range candidateURLs {
			if err := downloadFile(u, rawStoreIcon); err == nil {
				if info, stErr := os.Stat(rawStoreIcon); stErr == nil && info.Size() > 500 {
					cmd := exec.Command("sips", "-s", "format", "jpeg", "-s", "formatOptions", "95", "-z", "320", "320", rawStoreIcon, "--out", jpgStoreIcon)
					if err := cmd.Run(); err == nil {
						os.Remove(rawStoreIcon)
						return jpgStoreIcon
					}
					return rawStoreIcon
				}
			}
		}
	}

	// Prioritas 2 (Fallback): Ekstrak resolusi tertinggi dari file IPA jika aplikasi tidak tersedia di App Store
	iconPath, err := ExtractIPAIcon(ipaPath, outputDir)
	if err == nil && iconPath != "" {
		return iconPath
	}

	return ""
}

// Menyusun caption dengan pembatasan otomatis maksimal 1024 karakter Telegram API
func BuildIPACaption(meta AppMetadata) string {
	titleText := fmt.Sprintf("<b>%s</b>", meta.AppName)
	if meta.AppStoreURL != "" {
		titleText = fmt.Sprintf("<a href=\"%s\"><b>%s</b></a>", meta.AppStoreURL, meta.AppName)
	}

	var blockLines []string
	blockLines = append(blockLines, fmt.Sprintf("• Bundle ID: %s", meta.BundleID))
	blockLines = append(blockLines, fmt.Sprintf("• Category: %s", meta.Category))
	blockLines = append(blockLines, fmt.Sprintf("• Updated to: %s", meta.UpdatedTo))
	blockLines = append(blockLines, fmt.Sprintf("• Minimum iOS: %s", meta.MinIOS))

	if meta.IsPatched {
		blockLines = append(blockLines, "• Patched")
	}

	if meta.Modifier != "" {
		blockLines = append(blockLines, fmt.Sprintf("• Modified: %s", meta.Modifier))
	}

	if meta.ModifiedBy != "" {
		blockLines = append(blockLines, fmt.Sprintf("• Modified by: %s", meta.ModifiedBy))
	}

	if meta.Tweaker != "" {
		blockLines = append(blockLines, fmt.Sprintf("• Tweaked by %s", meta.Tweaker))
	}

	caption := fmt.Sprintf(
		"%s\n\n"+
			"<blockquote>%s</blockquote>",
		titleText,
		strings.Join(blockLines, "\n"),
	)

	const maxCaptionLength = 1024

	if strings.TrimSpace(meta.Note) != "" {
		safeNote := html.EscapeString(meta.Note)
		noteHeader := "\n\n<blockquote>• Note:\n"
		noteFooter := "</blockquote>"

		currentRunes := []rune(caption)
		allowedLen := maxCaptionLength - len(currentRunes) - len([]rune(noteHeader)) - len([]rune(noteFooter))

		if allowedLen > 15 {
			noteRunes := []rune(safeNote)
			if len(noteRunes) > allowedLen {
				safeNote = string(noteRunes[:allowedLen-3]) + "..."
			}
			caption += noteHeader + safeNote + noteFooter
		}
	}

	captionRunes := []rune(caption)
	if len(captionRunes) > maxCaptionLength {
		caption = string(captionRunes[:maxCaptionLength-3]) + "..."
	}

	return caption
}

func IsInjectDylibEnabled() bool {
	botConfigMutex.RLock()
	defer botConfigMutex.RUnlock()
	return botConfig.InjectDylib
}

func SetInjectDylibEnabled(enabled bool) {
	botConfigMutex.Lock()
	botConfig.InjectDylib = enabled
	if enabled {
		botConfig.InjectNoBlock = false
	}
	if botConfig.SendTarget == "" {
		botConfig.SendTarget = "group"
	}
	data, _ := json.MarshalIndent(botConfig, "", "  ")
	_ = os.WriteFile(botConfigFile, data, 0644)
	botConfigMutex.Unlock()
}

func IsInjectNoBlockEnabled() bool {
	botConfigMutex.RLock()
	defer botConfigMutex.RUnlock()
	return botConfig.InjectNoBlock
}

func SetInjectNoBlockEnabled(enabled bool) {
	botConfigMutex.Lock()
	botConfig.InjectNoBlock = enabled
	if enabled {
		botConfig.InjectDylib = false
	}
	if botConfig.SendTarget == "" {
		botConfig.SendTarget = "group"
	}
	data, _ := json.MarshalIndent(botConfig, "", "  ")
	_ = os.WriteFile(botConfigFile, data, 0644)
	botConfigMutex.Unlock()
}

func GetActiveInjectLabel() string {
	if IsInjectDylibEnabled() {
		return "🟢 <b>ON</b> (<code>libCoreCachef197f5.dylib</code>)"
	}
	if IsInjectNoBlockEnabled() {
		return "🔵 <b>ON - No Block Popup</b> (<code>libCoreCache119298.dylib</code>)"
	}
	return "🔴 <b>OFF</b>"
}

func findCyanBinary() (string, error) {
	if p, err := exec.LookPath("cyan"); err == nil {
		return p, nil
	}
	candidates := []string{
		"/opt/homebrew/bin/cyan",
		"/usr/local/bin/cyan",
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("perintah cyan tidak ditemukan di Terminal Mac")
}

// InjectDylibWithCyan menyuntikkan file .dylib ke dalam .ipa menggunakan cyan CLI.
func InjectDylibWithCyan(ipaPath string, dylibPath string) error {
	if _, err := os.Stat(dylibPath); err != nil {
		return fmt.Errorf("file dylib tidak ditemukan: %s", dylibPath)
	}

	cyanBin, err := findCyanBinary()
	if err != nil {
		return err
	}

	tmpOut := ipaPath + ".injected.ipa"
	_ = os.Remove(tmpOut)
	defer os.Remove(tmpOut)

	cmd := exec.Command(cyanBin, "-i", ipaPath, "-o", tmpOut, "-f", dylibPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("cyan gagal: %v (%s)", err, strings.TrimSpace(string(output)))
	}

	info, err := os.Stat(tmpOut)
	if err != nil || info.Size() == 0 {
		return fmt.Errorf("output IPA hasil inject tidak ditemukan atau kosong")
	}

	if err := os.Remove(ipaPath); err != nil {
		return err
	}
	return os.Rename(tmpOut, ipaPath)
}
