@echo off
setlocal
cd /d "%~dp0.."
if not exist build mkdir build
go build -ldflags="-H=windowsgui" -o .\build\tea.exe .\cmd\tea
exit /b %errorlevel%
