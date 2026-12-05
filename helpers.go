package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"image/png"
	"io"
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

type BotConfig struct {
	ResetDefault bool `json:"reset_default"`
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
		botConfig = BotConfig{ResetDefault: false}
		return
	}
	_ = json.Unmarshal(data, &botConfig)
}

func IsResetDefaultEnabled() bool {
	botConfigMutex.RLock()
	defer botConfigMutex.RUnlock()
	return botConfig.ResetDefault
}

func SetResetDefaultEnabled(enabled bool) {
	botConfigMutex.Lock()
	botConfig.ResetDefault = enabled
	data, _ := json.MarshalIndent(botConfig, "", "  ")
	_ = os.WriteFile(botConfigFile, data, 0644)
	botConfigMutex.Unlock()
}

func downloadFile(url string, filepath string) error {
	out, err := os.Create(filepath)
	if err != nil {
		return err
	}
	defer out.Close()

	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("server merespons dengan status: %s", resp.Status)
	}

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

	client := http.Client{Timeout: 5 * time.Second}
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

// ResetIPAToDefault membongkar file IPA, mengembalikan CFBundleDisplayName & CFBundleName di Info.plist,
// serta menimpa seluruh AppIcon di dalam .app dengan ikon resmi App Store yang bersih.
func ResetIPAToDefault(ipaPath string, meta AppMetadata) error {
	tempDir, err := os.MkdirTemp("./downloads", "reset_ipa_*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tempDir)

	if err := exec.Command("unzip", "-q", ipaPath, "-d", tempDir).Run(); err != nil {
		return fmt.Errorf("gagal unzip IPA: %w", err)
	}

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
	defaultName := strings.TrimSpace(meta.AppName)
	if defaultName == "" {
		if execName, ok := plistMap["CFBundleExecutable"].(string); ok && execName != "" {
			defaultName = execName
		}
	}
	if defaultName != "" {
		plistMap["CFBundleDisplayName"] = defaultName
		plistMap["CFBundleName"] = defaultName
	}

	// 2. Unduh ikon resmi resolusi tinggi dari App Store dan timpa ikon di dalam package .app
	if meta.ArtworkURL != "" {
		hiResURL := strings.Replace(meta.ArtworkURL, "100x100bb", "1024x1024bb", 1)
		hiResURL = strings.Replace(hiResURL, ".jpg", ".png", 1)

		cleanIconRaw := filepath.Join(tempDir, "clean_store_icon_raw")
		cleanIconPNG := filepath.Join(tempDir, "clean_store_icon.png")

		if err := downloadFile(hiResURL, cleanIconRaw); err != nil {
			_ = downloadFile(meta.ArtworkURL, cleanIconRaw)
		}

		if _, err := os.Stat(cleanIconRaw); err == nil {
			_ = exec.Command("sips", "-s", "format", "png", cleanIconRaw, "--out", cleanIconPNG).Run()
		}

		if _, err := os.Stat(cleanIconPNG); err == nil {
			appFiles, _ := os.ReadDir(appBundleDir)
			replacedAny := false

			for _, f := range appFiles {
				if f.IsDir() {
					continue
				}
				lowerName := strings.ToLower(f.Name())
				if strings.HasSuffix(lowerName, ".png") && strings.Contains(lowerName, "appicon") {
					targetIcon := filepath.Join(appBundleDir, f.Name())
					w, h := getPNGDimensions(targetIcon)
					if w > 0 && h > 0 {
						if err := exec.Command("sips", "-z", strconv.Itoa(h), strconv.Itoa(w), cleanIconPNG, "--out", targetIcon).Run(); err == nil {
							replacedAny = true
						}
					} else {
						if copyFile(cleanIconPNG, targetIcon) == nil {
							replacedAny = true
						}
					}
				}
			}

			// Fallback jika ikon lama hanya tersimpan di dalam Assets.car tanpa file PNG terpisah
			if !replacedAny {
				_ = exec.Command("sips", "-z", "120", "120", cleanIconPNG, "--out", filepath.Join(appBundleDir, "AppIcon60x60@2x.png")).Run()
				_ = exec.Command("sips", "-z", "180", "180", cleanIconPNG, "--out", filepath.Join(appBundleDir, "AppIcon60x60@3x.png")).Run()
				_ = exec.Command("sips", "-z", "152", "152", cleanIconPNG, "--out", filepath.Join(appBundleDir, "AppIcon76x76@2x~ipad.png")).Run()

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
			}
		}
	}

	// Simpan ulang Info.plist dalam format Binary Plist standar iOS
	updatedPlistBytes, err := plist.Marshal(plistMap, plist.BinaryFormat)
	if err != nil {
		return fmt.Errorf("gagal encode Info.plist: %w", err)
	}
	if err := os.WriteFile(infoPlistPath, updatedPlistBytes, 0644); err != nil {
		return fmt.Errorf("gagal menulis Info.plist: %w", err)
	}

	// 3. Kemas ulang menjadi file .ipa baru
	repackedIPA := filepath.Join(tempDir, "repacked.ipa")
	zipCmd := exec.Command("zip", "-qry", repackedIPA, ".")
	zipCmd.Dir = tempDir
	if err := zipCmd.Run(); err != nil {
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

	for _, f := range r.File {
		name := strings.ToLower(f.Name)
		if strings.HasPrefix(name, "payload/") && strings.HasSuffix(name, ".png") {
			if strings.Contains(name, "appicon") {
				iconFile = f
				if strings.Contains(name, "60x60@2x") || strings.Contains(name, "60x60@3x") || strings.Contains(name, "76x76@2x") {
					break
				}
			}
		}
	}

	if iconFile == nil {
		for _, f := range r.File {
			name := strings.ToLower(f.Name)
			if strings.HasPrefix(name, "payload/") && strings.HasSuffix(name, ".png") && strings.Contains(name, "icon") {
				iconFile = f
				break
			}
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
	cmd := exec.Command("sips", "-s", "format", "jpeg", rawIconPath, "--out", jpgOutputPath)
	if err := cmd.Run(); err == nil {
		os.Remove(rawIconPath)
		return jpgOutputPath, nil
	}

	return rawIconPath, nil
}

func GetAppIconThumbnail(meta AppMetadata, ipaPath, outputDir string) string {
	// Prioritas 1: Ambil ikon 100x100px dari App Store
	if meta.ArtworkURL != "" {
		rawStoreIcon := filepath.Join(outputDir, "raw_appstore_"+sanitizeFilename(meta.BundleID)+".png")
		jpgStoreIcon := filepath.Join(outputDir, "thumb_appstore_"+sanitizeFilename(meta.BundleID)+".jpg")

		if err := downloadFile(meta.ArtworkURL, rawStoreIcon); err == nil {
			cmd := exec.Command("sips", "-s", "format", "jpeg", rawStoreIcon, "--out", jpgStoreIcon)
			if err := cmd.Run(); err == nil {
				os.Remove(rawStoreIcon)
				return jpgStoreIcon
			}
			return rawStoreIcon
		}
	}

	// Prioritas 2 (Fallback): Ekstrak dari file IPA jika aplikasi tidak tersedia di App Store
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
