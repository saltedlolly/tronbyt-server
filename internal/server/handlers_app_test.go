package server

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tronbyt-server/internal/apps"
	"tronbyt-server/internal/auth"
	"tronbyt-server/internal/data"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

func TestHandleAddAppPost(t *testing.T) {
	s := newTestServer(t)

	user := data.User{Username: "testuser"}
	s.DB.Create(&user)
	device := data.Device{ID: "testdevice", Username: "testuser"}
	s.DB.Create(&device)

	// Mock SystemAppsCache
	s.systemAppsCache = []apps.AppMetadata{
		{
			ID:                  "Clock",
			RecommendedInterval: 5,
			Path:                "system-apps/apps/clock",
		},
	}

	form := url.Values{}
	form.Add("name", "Clock")
	form.Add("path", "system-apps/apps/clock/clock.star")
	form.Add("uinterval", "10") // Default

	req, _ := http.NewRequest(http.MethodPost, "/devices/testdevice/addapp", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	ctx := context.WithValue(req.Context(), userContextKey, &user)
	ctx = context.WithValue(ctx, deviceContextKey, &device)
	req = req.WithContext(ctx)

	rr := httptest.NewRecorder()
	handler := http.HandlerFunc(s.handleAddAppPost)
	handler.ServeHTTP(rr, req)

	// Verify DB
	var app data.App
	if err := s.DB.First(&app, "name = ?", "Clock").Error; err != nil {
		t.Fatalf("App not created")
	}

	// Check that form value is used (10)
	if app.UInterval != 10 {
		t.Errorf("Expected uinterval 10 (from form), got %d", app.UInterval)
	}

	// Check Enabled default
	if !app.Enabled {
		t.Errorf("App should be enabled")
	}
}

func TestHandleCommunityAppInstallGet(t *testing.T) {
	s := newTestServer(t)
	installedPath := "system-apps/apps/solarbeams"
	user := data.User{
		Username: "testuser",
		Devices: []data.Device{
			{ID: "kitchen", Name: "Kitchen", Username: "testuser", Type: data.DeviceRaspberryPi, Apps: []*data.App{{Name: "solar-beams", Path: &installedPath}}},
			{ID: "office", Name: "Office", Username: "testuser", Type: data.DeviceRaspberryPiWide},
			{ID: "hall", Name: "Hall", Username: "testuser", Type: data.DeviceRaspberryPiSquare},
		},
	}
	s.systemAppsCache = []apps.AppMetadata{{
		Manifest: apps.Manifest{
			ID:            "solar-beams",
			Name:          "Solar Beams",
			Author:        "brombromb",
			Summary:       "Solar visualisation",
			Desc:          "Kinetic visualisation of sunlight.",
			Supports2x:    true,
			Supports64x64: true,
			Published:     "2025-01-20",
			Updated:       "2026-05-15T00:04:16Z",
		},
		Path:          "system-apps/apps/solarbeams",
		Preview:       "solarbeams/solarbeams.webp",
		Preview2x:     "solarbeams/solarbeams@2x.webp",
		PreviewSquare: "solarbeams/solarbeams@64x64.webp",
	}}

	req := httptest.NewRequest(http.MethodGet, "/install/community/solarbeams", nil)
	req.SetPathValue("app", "solarbeams")
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, &user))
	rr := httptest.NewRecorder()

	s.handleCommunityAppInstallGet(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), "Solar Beams")
	assert.Contains(t, rr.Body.String(), "brombromb")
	assert.Contains(t, rr.Body.String(), "Solar visualisation")
	assert.Contains(t, rr.Body.String(), "Kinetic visualisation of sunlight.")
	assert.Contains(t, rr.Body.String(), "Standard / 1x")
	assert.Contains(t, rr.Body.String(), "Wide / 2x")
	assert.Contains(t, rr.Body.String(), "Square")
	assert.Contains(t, rr.Body.String(), "20 January 2025")
	assert.Contains(t, rr.Body.String(), "15 May 2026")
	assert.NotContains(t, rr.Body.String(), "2026-05-15T00:04:16Z</time>")
	assert.Contains(t, rr.Body.String(), "Kitchen")
	assert.Contains(t, rr.Body.String(), "Office")
	assert.Contains(t, rr.Body.String(), "Hall")
	assert.Contains(t, rr.Body.String(), "/preview/app/solar-beams?display=standard")
	assert.Contains(t, rr.Body.String(), "/preview/app/solar-beams?display=wide")
	assert.Contains(t, rr.Body.String(), "/preview/app/solar-beams?display=square")
	assert.Contains(t, rr.Body.String(), "width: 128px; aspect-ratio: 64 / 32")
	assert.Contains(t, rr.Body.String(), "width: 256px; aspect-ratio: 128 / 64")
	assert.Contains(t, rr.Body.String(), "width: 128px; aspect-ratio: 64 / 64")
	assert.Contains(t, rr.Body.String(), "Add to which device?")
	assert.Equal(t, 1, strings.Count(rr.Body.String(), `class="install-device-installed">Installed</span>`))
	assert.NotContains(t, rr.Body.String(), "Add Solar Beams to which device?")
	assert.NotContains(t, rr.Body.String(), "Community App")
}

func TestFormatManifestDate(t *testing.T) {
	tests := map[string]string{
		"RFC 3339":       "2026-05-15T00:04:16Z",
		"date only":      "2026-05-15",
		"date and time":  "2026-05-15 13:45",
		"empty":          "",
		"unknown format": "May 2026",
	}

	want := map[string]string{
		"RFC 3339":       "15 May 2026",
		"date only":      "15 May 2026",
		"date and time":  "15 May 2026",
		"empty":          "",
		"unknown format": "May 2026",
	}

	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, want[name], formatManifestDate(input))
		})
	}
}

func TestHandleCommunityAppInstallGetWithoutDevicesOffersDeviceCreation(t *testing.T) {
	s := newTestServer(t)
	user := data.User{Username: "testuser"}
	s.systemAppsCache = []apps.AppMetadata{{
		Manifest: apps.Manifest{ID: "solar-beams", Name: "Solar Beams"},
		Path:     "system-apps/apps/solarbeams",
	}}

	req := httptest.NewRequest(http.MethodGet, "/install/community/solarbeams", nil)
	req.SetPathValue("app", "solarbeams")
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, &user))
	rr := httptest.NewRecorder()

	s.handleCommunityAppInstallGet(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), "You need to create a device before adding an app.")
	assert.Contains(t, rr.Body.String(), `href="/devices/create"`)
	assert.Contains(t, rr.Body.String(), "Create Device")
	assert.NotContains(t, rr.Body.String(), `method="post"`)
}

func TestHandleCommunityAppInstallGetShowsChooserForOneCompatibleDevice(t *testing.T) {
	s := newTestServer(t)
	user := data.User{
		Username: "testuser",
		Devices:  []data.Device{{ID: "kitchen", Name: "Kitchen", Username: "testuser"}},
	}
	s.systemAppsCache = []apps.AppMetadata{{
		Manifest: apps.Manifest{ID: "solar-beams", Name: "Solar Beams"},
		Path:     "system-apps/apps/solarbeams",
	}}

	req := httptest.NewRequest(http.MethodGet, "/install/community/solarbeams", nil)
	req.SetPathValue("app", "solarbeams")
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, &user))
	rr := httptest.NewRecorder()

	s.handleCommunityAppInstallGet(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), "Add to which device?")
	assert.Contains(t, rr.Body.String(), "Kitchen")
	assert.Contains(t, rr.Body.String(), `name="device_id"`)
	assert.Contains(t, rr.Body.String(), `value="kitchen"`)
	assert.NotContains(t, rr.Body.String(), `.requestSubmit()`)

	var count int64
	require.NoError(t, s.DB.Model(&data.App{}).Count(&count).Error)
	assert.Zero(t, count, "GET must not create the app before the form POST")
}

func TestHandleCommunityAppInstallShowsIncompatibleSquareDevice(t *testing.T) {
	s := newTestServer(t)
	user := data.User{
		Username: "testuser",
		Devices: []data.Device{{
			ID:       "square",
			Name:     "Square display",
			Username: "testuser",
			Type:     data.DeviceRaspberryPiSquare,
		}},
	}
	s.systemAppsCache = []apps.AppMetadata{{
		Manifest: apps.Manifest{ID: "solar-beams", Name: "Solar Beams"},
		Path:     "system-apps/apps/solarbeams",
		Preview:  "solarbeams/solarbeams.webp",
	}}

	req := httptest.NewRequest(http.MethodGet, "/install/community/solarbeams", nil)
	req.SetPathValue("app", "solarbeams")
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, &user))
	rr := httptest.NewRecorder()

	s.handleCommunityAppInstallGet(rr, req)

	require.Equal(t, http.StatusOK, rr.Code)
	assert.Contains(t, rr.Body.String(), "Square display")
	assert.Contains(t, rr.Body.String(), "This app is not compatible with Square displays.")
	assert.Contains(t, rr.Body.String(), "disabled")
	assert.NotContains(t, rr.Body.String(), `id="install-community-app"`)
	assert.NotContains(t, rr.Body.String(), `.requestSubmit()`)
}

func TestHandleAppsViewerConnection(t *testing.T) {
	s := newTestServer(t)
	s.Config.AppsViewerURL = "https://viewer.example/apps/"

	t.Run("redirects a valid request to the configured viewer", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/integrations/apps-viewer/connect?protocol=1&state=0123456789abcdef", nil)
		rr := httptest.NewRecorder()

		s.handleAppsViewerConnection(rr, req)

		require.Equal(t, http.StatusSeeOther, rr.Code)
		assert.Equal(t, "no-store", rr.Header().Get("Cache-Control"))
		assert.Equal(t, "https://viewer.example/apps/?protocol=1&state=0123456789abcdef&tronbyt_connection=confirmed", rr.Header().Get("Location"))
	})

	t.Run("rejects a request without a protocol", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/integrations/apps-viewer/connect?state=0123456789abcdef", nil)
		rr := httptest.NewRecorder()

		s.handleAppsViewerConnection(rr, req)

		assert.Equal(t, http.StatusBadRequest, rr.Code)
		assert.Contains(t, rr.Body.String(), "Unsupported App Viewer protocol")
	})

	t.Run("rejects an unsupported protocol", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/integrations/apps-viewer/connect?protocol=2&state=0123456789abcdef", nil)
		rr := httptest.NewRecorder()

		s.handleAppsViewerConnection(rr, req)

		assert.Equal(t, http.StatusBadRequest, rr.Code)
		assert.Contains(t, rr.Body.String(), "Unsupported App Viewer protocol")
	})

	t.Run("rejects an invalid state", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/integrations/apps-viewer/connect?protocol=1&state=too-short", nil)
		rr := httptest.NewRecorder()

		s.handleAppsViewerConnection(rr, req)

		assert.Equal(t, http.StatusBadRequest, rr.Code)
	})
}

func TestAppsViewerCallbackRequiresHTTPSForPublicHosts(t *testing.T) {
	s := newTestServer(t)

	for _, callback := range []string{
		"http://localhost:8888/app-viewer/",
		"http://viewer:8888/app-viewer/",
		"http://viewer.local:8888/app-viewer/",
		"http://viewer.home.arpa:8888/app-viewer/",
		"http://127.0.0.1:8888/app-viewer/",
		"http://192.168.1.78:8888/app-viewer/",
		"http://[::1]:8888/app-viewer/",
		"http://[fd00::20]:8888/app-viewer/",
	} {
		t.Run("allows "+callback, func(t *testing.T) {
			s.Config.AppsViewerURL = callback
			redirect, err := s.appsViewerCallbackURL("0123456789abcdef")
			require.NoError(t, err)
			assert.Contains(t, redirect, "tronbyt_connection=confirmed")
		})
	}

	for _, callback := range []string{
		"http://viewer.example/app-viewer/",
		"http://8.8.8.8/app-viewer/",
		"http://172.32.0.1/app-viewer/",
	} {
		t.Run("rejects "+callback, func(t *testing.T) {
			s.Config.AppsViewerURL = callback
			_, err := s.appsViewerCallbackURL("0123456789abcdef")
			require.ErrorContains(t, err, "must use HTTPS")
		})
	}

	s.Config.AppsViewerURL = "https://viewer.example/app-viewer/"
	_, err := s.appsViewerCallbackURL("0123456789abcdef")
	require.NoError(t, err)
}

func TestAppsViewerConnectionResumesAfterPasswordLogin(t *testing.T) {
	s := newTestServer(t)
	s.Config.AppsViewerURL = "https://viewer.example/apps/"
	passwordHash, err := auth.HashPassword("correct horse battery staple")
	require.NoError(t, err)
	require.NoError(t, s.DB.Create(&data.User{Username: "testuser", Password: passwordHash}).Error)

	testServer := httptest.NewServer(s)
	t.Cleanup(testServer.Close)
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	connectPath := "/integrations/apps-viewer/connect?protocol=1&state=0123456789abcdef"
	response, err := client.Get(testServer.URL + connectPath)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, http.StatusSeeOther, response.StatusCode)
	assert.Equal(t, "/auth/login?apps_viewer=1", response.Header.Get("Location"))

	response, err = client.Get(testServer.URL + response.Header.Get("Location"))
	require.NoError(t, err)
	loginBody, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, http.StatusOK, response.StatusCode)
	assert.Contains(t, string(loginBody), "Sign in to verify your Tronbyt Server with the Tronbyt App Viewer website.")

	form := url.Values{
		"username": {"testuser"},
		"password": {"correct horse battery staple"},
	}
	response, err = client.PostForm(testServer.URL+"/auth/login", form)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, http.StatusSeeOther, response.StatusCode)
	assert.Equal(t, connectPath, response.Header.Get("Location"))

	response, err = client.Get(testServer.URL + connectPath)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, http.StatusSeeOther, response.StatusCode)
	assert.Equal(t, "https://viewer.example/apps/?protocol=1&state=0123456789abcdef&tronbyt_connection=confirmed", response.Header.Get("Location"))
}

func TestHandleCommunityAppInstallPost(t *testing.T) {
	s := newTestServer(t)
	user := data.User{Username: "testuser"}
	require.NoError(t, s.DB.Create(&user).Error)
	device := data.Device{ID: "kitchen", Name: "Kitchen", Username: user.Username}
	require.NoError(t, s.DB.Create(&device).Error)
	user.Devices = []data.Device{device}
	s.systemAppsCache = []apps.AppMetadata{{
		Manifest: apps.Manifest{
			ID:                  "solar-beams",
			Name:                "Solar Beams",
			RecommendedInterval: 5,
		},
		Path: "system-apps/apps/solarbeams",
	}}

	form := url.Values{"device_id": {device.ID}}
	req := httptest.NewRequest(http.MethodPost, "/install/community/solarbeams", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetPathValue("app", "solarbeams")
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, &user))
	rr := httptest.NewRecorder()

	s.handleCommunityAppInstallPost(rr, req)

	require.Equal(t, http.StatusSeeOther, rr.Code)
	assert.Regexp(t, `^/devices/kitchen/[0-9]+/config\?delete_on_cancel=true$`, rr.Header().Get("Location"))

	var installed data.App
	require.NoError(t, s.DB.Where("device_id = ?", device.ID).First(&installed).Error)
	assert.Equal(t, "solar-beams", installed.Name)
	assert.Equal(t, 5, installed.UInterval)
	require.NotNil(t, installed.Path)
	assert.Equal(t, "system-apps/apps/solarbeams", *installed.Path)
}

func TestHandleCommunityAppInstallPostRejectsIncompatibleSquareDevice(t *testing.T) {
	s := newTestServer(t)
	user := data.User{Username: "testuser"}
	require.NoError(t, s.DB.Create(&user).Error)
	device := data.Device{
		ID:       "square",
		Name:     "Square display",
		Username: user.Username,
		Type:     data.DeviceRaspberryPiSquare,
	}
	require.NoError(t, s.DB.Create(&device).Error)
	user.Devices = []data.Device{device}
	s.systemAppsCache = []apps.AppMetadata{{
		Manifest: apps.Manifest{ID: "solar-beams", Name: "Solar Beams"},
		Path:     "system-apps/apps/solarbeams",
	}}

	form := url.Values{"device_id": {device.ID}}
	req := httptest.NewRequest(http.MethodPost, "/install/community/solarbeams", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetPathValue("app", "solarbeams")
	req = req.WithContext(context.WithValue(req.Context(), userContextKey, &user))
	rr := httptest.NewRecorder()

	s.handleCommunityAppInstallPost(rr, req)

	require.Equal(t, http.StatusConflict, rr.Code)
	assert.Contains(t, rr.Body.String(), "not compatible")
	var count int64
	require.NoError(t, s.DB.Model(&data.App{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestHandleCommunityAppInstallRejectsUnknownAppAndDevice(t *testing.T) {
	s := newTestServer(t)
	user := data.User{
		Username: "testuser",
		Devices:  []data.Device{{ID: "kitchen", Username: "testuser"}},
	}
	s.systemAppsCache = []apps.AppMetadata{{
		Manifest: apps.Manifest{ID: "solar-beams", Name: "Solar Beams"},
		Path:     "system-apps/apps/solarbeams",
	}}

	t.Run("unknown app", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/install/community/unknown", nil)
		req.SetPathValue("app", "unknown")
		req = req.WithContext(context.WithValue(req.Context(), userContextKey, &user))
		rr := httptest.NewRecorder()

		s.handleCommunityAppInstallGet(rr, req)

		assert.Equal(t, http.StatusNotFound, rr.Code)
	})

	t.Run("device belonging to another user", func(t *testing.T) {
		form := url.Values{"device_id": {"someone-elses-device"}}
		req := httptest.NewRequest(http.MethodPost, "/install/community/solarbeams", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.SetPathValue("app", "solarbeams")
		req = req.WithContext(context.WithValue(req.Context(), userContextKey, &user))
		rr := httptest.NewRecorder()

		s.handleCommunityAppInstallPost(rr, req)

		assert.Equal(t, http.StatusNotFound, rr.Code)
	})
}

func TestHandleConfigAppPost(t *testing.T) {
	s := newTestServer(t)

	user := data.User{Username: "testuser"}
	s.DB.Create(&user)
	device := data.Device{ID: "testdevice", Username: "testuser"}
	s.DB.Create(&device)
	app := data.App{
		DeviceID: "testdevice",
		Iname:    "100",
		Name:     "TestApp",
		Enabled:  true,
	}
	s.DB.Create(&app)

	// JSON payload
	payload := `{"enabled": false, "autopin": true, "uinterval": 30, "display_time": 10, "notes": "Updated", "config": {"key": "val"}}`

	req, _ := http.NewRequest(http.MethodPost, "/devices/testdevice/100/config", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")

	ctx := context.WithValue(req.Context(), userContextKey, &user)
	ctx = context.WithValue(ctx, deviceContextKey, &device)
	ctx = context.WithValue(ctx, appContextKey, &app)
	req = req.WithContext(ctx)

	rr := httptest.NewRecorder()
	handler := http.HandlerFunc(s.handleConfigAppPost)
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusSeeOther {
		t.Errorf("handler returned wrong status code: got %v want %v", rr.Code, http.StatusSeeOther)
	}

	var updatedApp data.App
	s.DB.First(&updatedApp, "iname = ?", "100")
	if updatedApp.Enabled {
		t.Errorf("App should be disabled")
	}
	if !updatedApp.AutoPin {
		t.Errorf("App should be auto-pinned")
	}
	if val, ok := updatedApp.Config["key"].(string); !ok || val != "val" {
		t.Errorf("App config not updated")
	}
}

func TestHandleConfigAppPost_TimeFormat(t *testing.T) {
	s := newTestServer(t)

	user := data.User{Username: "testuser"}
	s.DB.Create(&user)
	device := data.Device{ID: "testdevice", Username: "testuser"}
	s.DB.Create(&device)
	app := data.App{
		DeviceID: "testdevice",
		Iname:    "101",
		Name:     "TimeApp",
		Enabled:  true,
	}
	s.DB.Create(&app)

	// JSON payload with seconds in time
	payload := `{"start_time": "04:00:00", "end_time": "22:30:59"}`

	req, err := http.NewRequest(http.MethodPost, "/devices/testdevice/101/config", strings.NewReader(payload))
	if err != nil {
		t.Fatalf("Failed to create request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")

	ctx := context.WithValue(req.Context(), userContextKey, &user)
	ctx = context.WithValue(ctx, deviceContextKey, &device)
	ctx = context.WithValue(ctx, appContextKey, &app)
	req = req.WithContext(ctx)

	rr := httptest.NewRecorder()
	handler := http.HandlerFunc(s.handleConfigAppPost)
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusSeeOther {
		t.Errorf("handler returned wrong status code: got %v want %v", rr.Code, http.StatusSeeOther)
	}

	var updatedApp data.App
	s.DB.First(&updatedApp, "iname = ?", "101")

	if updatedApp.StartTime == nil {
		t.Error("Expected StartTime to be '04:00', but it was nil")
	} else if *updatedApp.StartTime != "04:00" {
		t.Errorf("Expected StartTime '04:00', got %q", *updatedApp.StartTime)
	}
	if updatedApp.EndTime == nil {
		t.Error("Expected EndTime to be '22:30', but it was nil")
	} else if *updatedApp.EndTime != "22:30" {
		t.Errorf("Expected EndTime '22:30', got %q", *updatedApp.EndTime)
	}
}

func TestHandleUploadAppPost_Zip(t *testing.T) {
	s := newTestServer(t)

	user := data.User{Username: "testuser"}
	s.DB.Create(&user)
	device := data.Device{ID: "testdevice", Username: "testuser"}
	s.DB.Create(&device)

	// Create a ZIP file in memory
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	// Add .star file
	f, err := zw.Create("testapp.star")
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write([]byte("print('hello world')"))
	if err != nil {
		t.Fatal(err)
	}

	// Add .webp file (dummy content)
	f, err = zw.Create("testapp.webp")
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write([]byte("fake image data"))
	if err != nil {
		t.Fatal(err)
	}

	// Add manifest.yaml
	f, err = zw.Create("manifest.yaml")
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write([]byte("packageName: manifest-app"))
	if err != nil {
		t.Fatal(err)
	}

	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	// Prepare Multipart Request
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", "testapp.zip")
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(part, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, "/devices/testdevice/uploadapp", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	ctx := context.WithValue(req.Context(), userContextKey, &user)
	ctx = context.WithValue(ctx, deviceContextKey, &device)
	req = req.WithContext(ctx)

	rr := httptest.NewRecorder()
	handler := http.HandlerFunc(s.handleUploadAppPost)
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusSeeOther {
		t.Errorf("handler returned wrong status code: got %v want %v", rr.Code, http.StatusSeeOther)
	}

	// Verify Extraction - should be in manifest-app based on packageName
	appDir := filepath.Join(s.DataDir, "users", "testuser", "apps", "manifest-app")
	if _, err := os.Stat(filepath.Join(appDir, "testapp.star")); os.IsNotExist(err) {
		t.Error("testapp.star not found in extracted dir (expected manifest-app dir)")
	}
	if _, err := os.Stat(filepath.Join(appDir, "testapp.webp")); os.IsNotExist(err) {
		t.Error("testapp.webp not found in extracted dir")
	}
	if _, err := os.Stat(filepath.Join(appDir, "manifest.yaml")); os.IsNotExist(err) {
		t.Error("manifest.yaml not found in extracted dir")
	}

	// Verify Preview - should match appName (manifest-app) inside appDir
	previewPath := filepath.Join(appDir, "manifest-app.webp")
	if _, err := os.Stat(previewPath); os.IsNotExist(err) {
		t.Errorf("Preview image not found in %s", previewPath)
	}
}

func TestHandleUploadAppPost_Zip_EdgeCases(t *testing.T) {
	s := newTestServer(t)

	user := data.User{Username: "testuser"}
	s.DB.Create(&user)
	device := data.Device{ID: "testdevice", Username: "testuser"}
	s.DB.Create(&device)

	tests := []struct {
		name           string
		zipContent     map[string]string
		zipFilename    string
		expectDirName  string // Name of the directory in users/testuser/apps/
		expectFiles    []string
		expectedStatus int
	}{
		{
			name: "No Manifest",
			zipContent: map[string]string{
				"script.star": "print('hello')",
			},
			zipFilename:    "nomanifest.zip",
			expectDirName:  "nomanifest",
			expectFiles:    []string{"script.star"},
			expectedStatus: http.StatusSeeOther,
		},
		{
			name: "Invalid PackageName",
			zipContent: map[string]string{
				"script.star":   "print('hello')",
				"manifest.yaml": "packageName: 'invalid name!'",
			},
			zipFilename:    "invalidpkg.zip",
			expectDirName:  "invalidpkg",
			expectFiles:    []string{"script.star", "manifest.yaml"},
			expectedStatus: http.StatusSeeOther,
		},
		{
			name: "Only Star",
			zipContent: map[string]string{
				"onlystar.star": "print('hello')",
			},
			zipFilename:    "onlystar.zip",
			expectDirName:  "onlystar",
			expectFiles:    []string{"onlystar.star"},
			expectedStatus: http.StatusSeeOther,
		},
		{
			name: "Only Webp",
			zipContent: map[string]string{
				"image.webp": "fake image data",
			},
			zipFilename:    "onlywebp.zip",
			expectDirName:  "onlywebp",
			expectFiles:    []string{"image.webp"},
			expectedStatus: http.StatusSeeOther,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Create ZIP
			var buf bytes.Buffer
			zw := zip.NewWriter(&buf)
			for name, content := range tc.zipContent {
				f, err := zw.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				_, err = f.Write([]byte(content))
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}

			// Create Request
			body := &bytes.Buffer{}
			writer := multipart.NewWriter(body)
			part, err := writer.CreateFormFile("file", tc.zipFilename)
			if err != nil {
				t.Fatal(err)
			}
			_, err = io.Copy(part, &buf)
			if err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}

			req, _ := http.NewRequest(http.MethodPost, "/devices/testdevice/uploadapp", body)
			req.Header.Set("Content-Type", writer.FormDataContentType())

			ctx := context.WithValue(req.Context(), userContextKey, &user)
			ctx = context.WithValue(ctx, deviceContextKey, &device)
			req = req.WithContext(ctx)

			rr := httptest.NewRecorder()
			handler := http.HandlerFunc(s.handleUploadAppPost)
			handler.ServeHTTP(rr, req)

			if rr.Code != tc.expectedStatus {
				t.Errorf("handler returned wrong status code: got %v want %v", rr.Code, tc.expectedStatus)
			}

			if tc.expectDirName != "" {
				appDir := filepath.Join(s.DataDir, "users", "testuser", "apps", tc.expectDirName)
				if _, err := os.Stat(appDir); os.IsNotExist(err) {
					t.Errorf("App directory %s not found", appDir)
				}

				for _, f := range tc.expectFiles {
					if _, err := os.Stat(filepath.Join(appDir, f)); os.IsNotExist(err) {
						t.Errorf("File %s not found in app directory", f)
					}
				}
			}
		})
	}
}

func TestHandleUploadAppPost_CorruptedZip(t *testing.T) {
	s := newTestServer(t)
	user := data.User{Username: "testuser"}
	s.DB.Create(&user)
	device := data.Device{ID: "testdevice", Username: "testuser"}
	s.DB.Create(&device)

	// Create a corrupted zip (just random bytes)
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", "corrupt.zip")
	if err != nil {
		t.Fatal(err)
	}
	_, err = part.Write([]byte("this is not a zip file"))
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	req, _ := http.NewRequest(http.MethodPost, "/devices/testdevice/uploadapp", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	ctx := context.WithValue(req.Context(), userContextKey, &user)
	ctx = context.WithValue(ctx, deviceContextKey, &device)
	req = req.WithContext(ctx)

	rr := httptest.NewRecorder()
	handler := http.HandlerFunc(s.handleUploadAppPost)
	handler.ServeHTTP(rr, req)

	// Expecting 500 Internal Server Error because unzip fails
	if rr.Code != http.StatusInternalServerError {
		t.Errorf("handler returned wrong status code for corrupt zip: got %v want %v", rr.Code, http.StatusInternalServerError)
	}
}

func TestHandleDeleteApp_UnpinsApp(t *testing.T) {
	s := newTestServer(t)

	user := data.User{Username: "testuser"}
	s.DB.Create(&user)
	device := data.Device{ID: "testdevice", Username: "testuser"}
	s.DB.Create(&device)

	iname := "app1"
	app := data.App{
		DeviceID: "testdevice",
		Iname:    iname,
		Name:     "Test App",
		Enabled:  true,
	}
	s.DB.Create(&app)

	// Pin the app
	if _, err := gorm.G[data.Device](s.DB).Where("id = ?", device.ID).Update(context.Background(), "pinned_app", iname); err != nil {
		t.Fatalf("failed to pin app: %v", err)
	}

	// Verify it is pinned
	var dev data.Device
	s.DB.First(&dev, "id = ?", "testdevice")
	if dev.PinnedApp == nil || *dev.PinnedApp != iname {
		t.Fatalf("Setup failed: app should be pinned")
	}

	// Create request
	req, _ := http.NewRequest(http.MethodPost, "/devices/testdevice/"+iname+"/delete", nil)

	// Set context
	ctx := context.WithValue(req.Context(), userContextKey, &user)
	ctx = context.WithValue(ctx, deviceContextKey, &dev) // Pass the device from DB
	ctx = context.WithValue(ctx, appContextKey, &app)
	req = req.WithContext(ctx)

	rr := httptest.NewRecorder()
	handler := http.HandlerFunc(s.handleDeleteApp)
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("handler returned wrong status code: got %v want %v", rr.Code, http.StatusOK)
	}

	// Verify app is deleted
	count, _ := gorm.G[data.App](s.DB).Where("device_id = ? AND iname = ?", "testdevice", iname).Count(context.Background(), "*")
	if count != 0 {
		t.Errorf("App was not deleted")
	}

	// Verify app is unpinned
	s.DB.First(&dev, "id = ?", "testdevice")
	if dev.PinnedApp != nil {
		t.Errorf("App was not unpinned, PinnedApp is: %v", *dev.PinnedApp)
	}
}

func TestHandleDeleteApp_NotPinned(t *testing.T) {
	s := newTestServer(t)

	user := data.User{Username: "testuser"}
	s.DB.Create(&user)
	device := data.Device{ID: "testdevice", Username: "testuser"}
	s.DB.Create(&device)

	iname := "app1"
	app := data.App{
		DeviceID: "testdevice",
		Iname:    iname,
		Name:     "Test App",
		Enabled:  true,
	}
	s.DB.Create(&app)

	// Ensure NOT pinned
	if _, err := gorm.G[data.Device](s.DB).Where("id = ?", device.ID).Update(context.Background(), "pinned_app", nil); err != nil {
		t.Fatalf("failed to unpin app: %v", err)
	}

	// Create request
	req, _ := http.NewRequest(http.MethodPost, "/devices/testdevice/"+iname+"/delete", nil)

	// Set context
	ctx := context.WithValue(req.Context(), userContextKey, &user)
	ctx = context.WithValue(ctx, deviceContextKey, &device)
	ctx = context.WithValue(ctx, appContextKey, &app)
	req = req.WithContext(ctx)

	rr := httptest.NewRecorder()
	handler := http.HandlerFunc(s.handleDeleteApp)
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("handler returned wrong status code: got %v want %v", rr.Code, http.StatusOK)
	}

	// Verify app is deleted
	count, _ := gorm.G[data.App](s.DB).Where("device_id = ? AND iname = ?", "testdevice", iname).Count(context.Background(), "*")
	if count != 0 {
		t.Errorf("App was not deleted")
	}
}

func TestHandleDeleteApp_ClearsNightModeApp(t *testing.T) {
	s := newTestServer(t)

	user := data.User{Username: "testuser"}
	s.DB.Create(&user)
	device := data.Device{ID: "testdevice", Username: "testuser", NightModeApp: "app1"}
	s.DB.Create(&device)

	iname := "app1"
	app := data.App{
		DeviceID: "testdevice",
		Iname:    iname,
		Name:     "Test App",
		Enabled:  true,
	}
	s.DB.Create(&app)

	// Verify NightModeApp is set
	var dev data.Device
	s.DB.First(&dev, "id = ?", "testdevice")
	if dev.NightModeApp != iname {
		t.Fatalf("Setup failed: NightModeApp should be set to %s, got %s", iname, dev.NightModeApp)
	}

	// Create request
	req, _ := http.NewRequest(http.MethodPost, "/devices/testdevice/"+iname+"/delete", nil)

	// Set context
	ctx := context.WithValue(req.Context(), userContextKey, &user)
	ctx = context.WithValue(ctx, deviceContextKey, &dev)
	ctx = context.WithValue(ctx, appContextKey, &app)
	req = req.WithContext(ctx)

	rr := httptest.NewRecorder()
	handler := http.HandlerFunc(s.handleDeleteApp)
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("handler returned wrong status code: got %v want %v", rr.Code, http.StatusOK)
	}

	// Verify NightModeApp is cleared
	s.DB.First(&dev, "id = ?", "testdevice")
	if dev.NightModeApp != "" {
		t.Errorf("NightModeApp was not cleared, is: %v", dev.NightModeApp)
	}
}

func TestMarkInstalledApps(t *testing.T) {
	s := &Server{
		DataDir: "/app/data",
	}

	systemApps := []apps.AppMetadata{
		{
			ID:       "weather",
			Name:     "Weather",
			FileName: "weather.star",
			Path:     "system-apps/apps/weather",
		},
		{
			ID:       "clock",
			Name:     "Clock",
			FileName: "clock.star",
			Path:     "system-apps/apps/clock",
		},
		{
			ID:       "oldapp",
			Name:     "Old App",
			FileName: "oldapp.star",
			Path:     "system-apps/apps/oldapp",
		},
		{
			ID:       "newapp",
			Name:     "New App",
			FileName: "newapp.star",
			Path:     "system-apps/apps/newapp",
		},
	}

	customApps := []apps.AppMetadata{
		{
			ID:       "mycustom",
			Name:     "My Custom App",
			FileName: "mycustom.star",
			Path:     "users/admin/apps/mycustom/mycustom.star",
		},
	}

	weatherPath := "system-apps/apps/weather"
	oldAppPath := "system-apps/apps/oldapp/oldapp.star"
	customAppPath := "users/admin/apps/mycustom"

	device := &data.Device{
		Apps: []*data.App{
			{
				Name: "Weather",
				Path: &weatherPath, // Directory format
			},
			{
				Name: "Old App",
				Path: &oldAppPath, // Legacy file format
			},
			{
				Name: "My Custom App",
				Path: &customAppPath, // Directory format for custom app
			},
			{
				Name: "New App",
				Path: nil, // Name match fallback
			},
		},
	}

	s.markInstalledApps(device, systemApps, customApps)

	// System Apps
	assert.True(t, systemApps[0].IsInstalled, "Weather should be installed (directory match)")
	assert.False(t, systemApps[1].IsInstalled, "Clock should not be installed")
	assert.True(t, systemApps[2].IsInstalled, "Old App should be installed (full path match)")
	assert.True(t, systemApps[3].IsInstalled, "New App should be installed (name match fallback)")

	// Custom Apps
	assert.True(t, customApps[0].IsInstalled, "My Custom App should be installed (directory match)")
}

func TestMarkInstalledApps_AbsolutePaths(t *testing.T) {
	s := &Server{
		DataDir: "/app/data",
	}

	systemApps := []apps.AppMetadata{
		{
			ID:       "weather",
			Name:     "Weather",
			FileName: "weather.star",
			Path:     "system-apps/apps/weather",
		},
	}

	absPath := "/app/data/system-apps/apps/weather/weather.star"

	device := &data.Device{
		Apps: []*data.App{
			{
				Name: "Weather",
				Path: &absPath, // Absolute path in DB
			},
		},
	}

	s.markInstalledApps(device, systemApps, nil)

	assert.True(t, systemApps[0].IsInstalled, "Weather should be installed (absolute to relative conversion match)")
}

// Toggling broken used to write the manifest back from a struct holding only
// broken/brokenReason, which destroyed every other key in the file - id, name,
// supports2x, tags, all of it. The whole point of the endpoint is a two-field
// edit, so the rest of the file has to survive it verbatim.
func TestUpdateAppBrokenStatusPreservesTheRestOfTheManifest(t *testing.T) {
	s := newTestServer(t)

	const original = `id: repro-demo
name: Repro Demo
author: bench
recommendedInterval: 30
supports2x: true
tags:
  - demo
published: "2026-01-01"
`
	appDir := filepath.Join(s.DataDir, "system-apps", "apps", "repro_demo")
	require.NoError(t, os.MkdirAll(appDir, 0o755))
	manifestPath := filepath.Join(appDir, "manifest.yaml")
	require.NoError(t, os.WriteFile(manifestPath, []byte(original), 0o644))

	user := data.User{Username: "testuser"}
	s.DB.Create(&user)

	toggle := func(path string, broken bool) {
		req, _ := http.NewRequest(http.MethodPost,
			path+"?app_name=repro_demo&package_name=repro_demo&broken_reason=testing", nil)
		req = req.WithContext(context.WithValue(req.Context(), userContextKey, &user))
		rr := httptest.NewRecorder()
		s.updateAppBrokenStatus(rr, req, broken)
		require.Equal(t, http.StatusOK, rr.Code)
	}

	assertSurvived := func(stage string) {
		t.Helper()
		var manifest map[string]any
		raw, err := os.ReadFile(manifestPath)
		require.NoError(t, err)
		require.NoError(t, yaml.Unmarshal(raw, &manifest))
		for key, want := range map[string]any{
			"id":                  "repro-demo",
			"name":                "Repro Demo",
			"author":              "bench",
			"recommendedInterval": 30,
			"supports2x":          true,
			"published":           "2026-01-01",
		} {
			assert.Equalf(t, want, manifest[key], "%s: %q was lost or altered", stage, key)
		}
		assert.Equalf(t, []any{"demo"}, manifest["tags"], "%s: tags were lost", stage)
	}

	toggle("/mark_app_broken", true)
	assertSurvived("after marking broken")
	var marked map[string]any
	raw, err := os.ReadFile(manifestPath)
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(raw, &marked))
	assert.Equal(t, true, marked["broken"])
	assert.Equal(t, "testing", marked["brokenReason"])

	toggle("/unmark_app_broken", false)
	assertSurvived("after unmarking broken")
	var cleared map[string]any
	raw, err = os.ReadFile(manifestPath)
	require.NoError(t, err)
	require.NoError(t, yaml.Unmarshal(raw, &cleared))
	assert.Equal(t, false, cleared["broken"])
	assert.Equal(t, "", cleared["brokenReason"])
}
