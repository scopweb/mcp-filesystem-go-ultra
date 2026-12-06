@echo off
cd /d "%~dp0"
if errorlevel 1 (
    echo [ERROR] Cannot enter the script directory.
    if not defined CI pause
    exit /b 1
)
echo Running server tests (internal/mcpserver)...
go test ./internal/... -v
echo.
echo Running core tests...
go test ./core/... -v
echo.
echo Running all tests...
go test ./tests/... -v
echo.
echo Running security tests...
go test ./tests/security/... -v
if not defined CI pause
