@echo off
REM ============================================================
REM  Build script for Windows - MCP Filesystem Ultra (v4+)
REM  Compiles all production binaries cleanly.
REM
REM  Double-click safe: Windows Terminal does not start in this
REM  folder, so the script anchors itself before any relative path.
REM  The 'pause' calls are skipped when CI is defined: the Windows
REM  runners execute this script and a pause would hang the job.
REM  Requires: Go 1.27.5 or newer
REM ============================================================
cd /d "%~dp0"
if errorlevel 1 (
    echo [ERROR] Cannot enter the script directory.
    if not defined CI pause
    exit /b 1
)

echo.
echo ==============================================
echo   MCP Filesystem Ultra - Windows Build
echo ==============================================
echo.

for /f "delims=" %%i in ('git rev-parse --short HEAD') do set GIT_COMMIT=%%i
for /f "delims=" %%i in ('powershell -NoProfile -Command "Get-Date -Format yyyy-MM-dd"') do set BUILD_DATE=%%i
set PKG=github.com/mcp/filesystem-ultra/internal/mcpserver
set GO_LDFLAGS=-ldflags=-s -w -X %PKG%.BuildCommit=%GIT_COMMIT% -X %PKG%.BuildDate=%BUILD_DATE%
set GO_FLAGS=-trimpath

REM Output directory - keeps the project root clean
set OUT_DIR=bin
if not exist %OUT_DIR% mkdir %OUT_DIR%

REM ------------------------------------------------------------
REM 1. Main server (standard, no embedded ripgrep)
REM ------------------------------------------------------------
echo [1/5] Building %OUT_DIR%\filesystem-ultra-v4.exe ...
if exist %OUT_DIR%\filesystem-ultra-v4.exe del %OUT_DIR%\filesystem-ultra-v4.exe
go build "%GO_LDFLAGS%" %GO_FLAGS% -o %OUT_DIR%\filesystem-ultra-v4.exe .\cmd\filesystem-ultra
if %ERRORLEVEL% neq 0 goto fail
copy /Y %OUT_DIR%\filesystem-ultra-v4.exe %OUT_DIR%\filesystem-ultra.exe >nul
echo   OK: %OUT_DIR%\filesystem-ultra-v4.exe
echo   OK: %OUT_DIR%\filesystem-ultra.exe

REM ------------------------------------------------------------
REM 2. Main server with embedded ripgrep (recommended for Claude)
REM ------------------------------------------------------------
echo.
echo [2/5] Building %OUT_DIR%\filesystem-ultra-v4-embed_rg.exe (with embedded ripgrep)...
if exist %OUT_DIR%\filesystem-ultra-v4-embed_rg.exe del %OUT_DIR%\filesystem-ultra-v4-embed_rg.exe
go build "%GO_LDFLAGS%" %GO_FLAGS% -tags embed_rg -o %OUT_DIR%\filesystem-ultra-v4-embed_rg.exe .\cmd\filesystem-ultra
if %ERRORLEVEL% neq 0 goto fail
echo   OK: %OUT_DIR%\filesystem-ultra-v4-embed_rg.exe

REM ------------------------------------------------------------
REM 3. MCP Proxy (stdio logging proxy with --model / --log-dir support)
REM    This is the CORRECT way. The old -tags proxy build is dead.
REM    Output name matches documentation (doc/MCP-PROXY.md).
REM ------------------------------------------------------------
echo.
echo [3/5] Building %OUT_DIR%\mcp-proxy.exe (logging proxy)...
if exist %OUT_DIR%\mcp-proxy.exe del %OUT_DIR%\mcp-proxy.exe
go build "%GO_LDFLAGS%" %GO_FLAGS% -o %OUT_DIR%\mcp-proxy.exe ./cmd/proxy
if %ERRORLEVEL% neq 0 goto fail
echo   OK: %OUT_DIR%\mcp-proxy.exe

REM ------------------------------------------------------------
REM 4. Dashboard (separate binary for logs/metrics/backups)
REM ------------------------------------------------------------
echo.
echo [4/5] Building %OUT_DIR%\filesystem-ultra-v4-dashboard.exe ...
if exist %OUT_DIR%\filesystem-ultra-v4-dashboard.exe del %OUT_DIR%\filesystem-ultra-v4-dashboard.exe
go build "%GO_LDFLAGS%" %GO_FLAGS% -o %OUT_DIR%\filesystem-ultra-v4-dashboard.exe ./cmd/dashboard/
if %ERRORLEVEL% neq 0 goto fail
echo   OK: %OUT_DIR%\filesystem-ultra-v4-dashboard.exe

REM ------------------------------------------------------------
REM 5. Claude Desktop bundle (.mcpb) from the server just built
REM ------------------------------------------------------------
echo.
echo [5/5] Packing dist\filesystem-ultra-win32.mcpb ...
powershell -NoProfile -File scripts\pack-mcpb.ps1 -Exe %OUT_DIR%\filesystem-ultra-v4.exe
if %ERRORLEVEL% neq 0 goto fail
echo   OK: dist\filesystem-ultra-*.mcpb

echo.
echo ==============================================
echo   BUILD SUCCESSFUL
echo ==============================================
echo.
echo   All binaries created inside: %OUT_DIR%\
echo.
echo     %OUT_DIR%\filesystem-ultra.exe               (same server, .mcpb entry name)
echo     %OUT_DIR%\filesystem-ultra-v4.exe
echo     %OUT_DIR%\filesystem-ultra-v4-embed_rg.exe   (recommended for Claude)
echo     %OUT_DIR%\mcp-proxy.exe                      (use this in Claude Desktop)
echo     %OUT_DIR%\filesystem-ultra-v4-dashboard.exe
echo     dist\filesystem-ultra-*-win32.mcpb
echo.
echo   IMPORTANT - Claude Desktop configuration:
echo     Use "%OUT_DIR%\mcp-proxy.exe"
echo.
echo   The project root now stays clean after builds.
echo.
goto end

:fail
echo.
echo [ERROR] Build failed!
if not defined CI pause
exit /b 1

:end
echo.
echo Done. You can now update your Claude Desktop config to use mcp-proxy.exe
echo.
if not defined CI pause