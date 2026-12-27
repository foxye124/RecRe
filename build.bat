@echo off
rem Needs Go 1.23 or newer from https://go.dev/dl/
cd /d "%~dp0"
set GOOS=windows
set GOARCH=amd64
set CGO_ENABLED=0
go build -trimpath -ldflags="-H windowsgui" -o RecRe.exe .
if errorlevel 1 (echo Build failed.) else (echo Built RecRe.exe)
pause
