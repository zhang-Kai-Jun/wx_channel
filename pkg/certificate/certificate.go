package certificate

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

type Subject struct {
	CN string
	OU string
	O  string
	L  string
	S  string
	C  string
}
type Certificate struct {
	Thumbprint string
	Subject    Subject
}

func fetchCertificatesInWindows() ([]Certificate, error) {
	var certificates []Certificate

	// 必须从 LocalMachine\Root 获取证书（Chromium 内核要求必须在本地计算机存储）
	cmd := "Get-ChildItem Cert:\\LocalMachine\\Root | Where-Object {$_.Subject -like '*SunnyNet*' -or $_.Subject -like '*Sunny*'}"
	ps := exec.Command("powershell.exe", "-Command", cmd)
	output, err := ps.CombinedOutput()
	if err == nil && len(output) > 0 {
		certificates = append(certificates, Certificate{
			Thumbprint: "SunnyNet",
			Subject: Subject{
				CN: "SunnyNet",
				O:  "SunnyNet",
			},
		})
	}

	return certificates, nil
}

func macOSCertificateUser() (*user.User, error) {
	if os.Geteuid() == 0 {
		if sudoUID := os.Getenv("SUDO_UID"); sudoUID != "" && sudoUID != "0" {
			return user.LookupId(sudoUID)
		}
		return nil, errors.New("无法确定证书所属用户，请以普通用户或通过 sudo 启动")
	}
	return user.Current()
}

func newMacOSSecurityCommand(certUser *user.User, args ...string) *exec.Cmd {
	if certUser != nil && certUser.Uid != strconv.Itoa(os.Geteuid()) {
		return exec.Command("/usr/bin/sudo", append([]string{"-H", "-u", "#" + certUser.Uid, "--", "/usr/bin/security"}, args...)...)
	}
	return exec.Command("/usr/bin/security", args...)
}

func parseKeychainCertificates(data []byte) ([]Certificate, error) {
	var certificates []Certificate
	for {
		block, rest := pem.Decode(data)
		if block == nil {
			return certificates, nil
		}
		data = rest
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		certificates = append(certificates, Certificate{
			Thumbprint: fmt.Sprintf("%X", sha256.Sum256(cert.Raw)),
			Subject: Subject{
				CN: cert.Subject.CommonName,
				OU: strings.Join(cert.Subject.OrganizationalUnit, ", "),
				O:  strings.Join(cert.Subject.Organization, ", "),
				L:  strings.Join(cert.Subject.Locality, ", "),
				S:  strings.Join(cert.Subject.Province, ", "),
				C:  strings.Join(cert.Subject.Country, ", "),
			},
		})
	}
}

func fetchCertificatesInMacOS() ([]Certificate, error) {
	certUser, err := macOSCertificateUser()
	if err != nil {
		return nil, err
	}
	output, err := newMacOSSecurityCommand(certUser, "find-certificate", "-a", "-p").Output()
	if err != nil {
		return nil, fmt.Errorf("获取证书时发生错误: %w", err)
	}
	return parseKeychainCertificates(output)
}

func checkMacOSCertificateTrusted(certName string) (bool, error) {
	certUser, err := macOSCertificateUser()
	if err != nil {
		return false, err
	}
	certData, err := newMacOSSecurityCommand(certUser, "find-certificate", "-c", certName, "-p").CombinedOutput()
	if err != nil || len(certData) == 0 {
		return false, nil
	}
	certFile, err := os.CreateTemp("/tmp", "wx_channel-root-ca-verify-*.cer")
	if err != nil {
		return false, fmt.Errorf("创建临时证书文件失败: %w", err)
	}
	certPath := certFile.Name()
	defer os.Remove(certPath)
	if _, err := certFile.Write(certData); err != nil {
		_ = certFile.Close()
		return false, err
	}
	if err := certFile.Close(); err != nil {
		return false, err
	}
	_ = os.Chmod(certPath, 0644)

	verifyCmd := newMacOSSecurityCommand(certUser, "verify-cert", "-c", certPath, "-p", "basic", "-l", "-L", "-q")
	if err := verifyCmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func fetchCertificates() ([]Certificate, error) {
	os_env := runtime.GOOS
	switch os_env {
	case "linux":
		fmt.Println("Running on Linux")
	case "darwin":
		return fetchCertificatesInMacOS()
	case "windows":
		return fetchCertificatesInWindows()
	default:
		fmt.Printf("Running on %s\n", os_env)
	}
	return nil, fmt.Errorf("unknown OS: %s", os_env)
}

func CheckCertificate(cert_name string) (bool, error) {
	certificates, err := fetchCertificates()
	if err != nil {
		return false, err
	}

	matchedCN := ""
	for _, cert := range certificates {
		if cert.Subject.CN == cert_name ||
			strings.Contains(cert.Subject.CN, cert_name) ||
			strings.Contains(cert_name, cert.Subject.CN) ||
			cert.Subject.O == cert_name ||
			strings.Contains(cert.Subject.O, cert_name) {
			matchedCN = cert.Subject.CN
			if matchedCN == "" {
				matchedCN = cert_name
			}
			break
		}
	}
	if matchedCN == "" {
		return false, nil
	}
	if runtime.GOOS == "darwin" {
		return checkMacOSCertificateTrusted(matchedCN)
	}
	return true, nil
}

func removeCertificateInWindows(cert_name string) error {
	// 首先尝试从当前用户存储删除
	cmd := fmt.Sprintf("Get-ChildItem Cert:\\CurrentUser\\Root | Where-Object {$_.Subject -like '*%s*'} | Remove-Item", cert_name)
	ps := exec.Command("powershell.exe", "-Command", cmd)
	output, err := ps.CombinedOutput()
	if err == nil {
		return nil // 成功从当前用户存储删除
	}

	// 如果当前用户存储删除失败，尝试从系统级存储删除
	cmd = fmt.Sprintf("Get-ChildItem Cert:\\LocalMachine\\Root | Where-Object {$_.Subject -like '*%s*'} | Remove-Item", cert_name)
	ps = exec.Command("powershell.exe", "-Command", cmd)
	output, err = ps.CombinedOutput()
	if err != nil {
		return fmt.Errorf("删除证书时发生错误，%s", string(output))
	}
	return nil
}

func removeCertificateInMacOS(cert_name string) error {
	certUser, err := macOSCertificateUser()
	if err != nil {
		return err
	}
	userKeychain := filepath.Join(certUser.HomeDir, "Library", "Keychains", "login.keychain-db")
	for _, keychain := range []string{userKeychain, "/Library/Keychains/System.keychain"} {
		output, findErr := newMacOSSecurityCommand(certUser, "find-certificate", "-a", "-p", keychain).Output()
		if findErr != nil {
			continue
		}
		certs, parseErr := parseKeychainCertificates(output)
		if parseErr != nil {
			return parseErr
		}
		for _, cert := range certs {
			if cert.Subject.CN != cert_name && !strings.Contains(cert.Subject.CN, cert_name) {
				continue
			}
			args := []string{"delete-certificate", "-t", "-Z", cert.Thumbprint, keychain}
			var cmd *exec.Cmd
			if keychain == "/Library/Keychains/System.keychain" {
				cmd = exec.Command("/usr/bin/security", append([]string{"execute-with-privileges", "/usr/bin/security"}, args...)...)
			} else {
				cmd = newMacOSSecurityCommand(certUser, args...)
			}
			if out, delErr := cmd.CombinedOutput(); delErr != nil {
				return fmt.Errorf("删除证书时发生错误: %w; output: %s", delErr, strings.TrimSpace(string(out)))
			}
			return nil
		}
	}
	return errors.New("未在钥匙串中找到匹配的根证书")
}

func RemoveCertificate(cert_name string) error {
	os_env := runtime.GOOS
	switch os_env {
	case "linux":
		return errors.New("Linux 系统暂不支持证书卸载功能")
	case "darwin":
		return removeCertificateInMacOS(cert_name)
	case "windows":
		return removeCertificateInWindows(cert_name)
	default:
		return fmt.Errorf("不支持的操作系统: %s", os_env)
	}
}

func installCertificateInWindows(cert_data []byte) error {
	cert_file, err := os.CreateTemp("", "SunnyRoot.cer")
	if err != nil {
		return fmt.Errorf("没有创建证书的权限，%v", err.Error())
	}
	defer os.Remove(cert_file.Name())
	if _, err := cert_file.Write(cert_data); err != nil {
		return fmt.Errorf("获取证书失败，%v", err.Error())
	}
	if err := cert_file.Close(); err != nil {
		return fmt.Errorf("生成证书失败，%v", err.Error())
	}

	// 微信视频号 Chromium 内核必须要求证书安装在 LocalMachine\Root (本地计算机根证书)
	cmd := fmt.Sprintf("Import-Certificate -FilePath '%s' -CertStoreLocation Cert:\\LocalMachine\\Root", cert_file.Name())
	ps := exec.Command("powershell.exe", "-Command", cmd)
	output, err2 := ps.CombinedOutput()
	if err2 == nil {
		// 同时存入 CurrentUser 做双重保障
		_ = exec.Command("powershell.exe", "-Command", fmt.Sprintf("Import-Certificate -FilePath '%s' -CertStoreLocation Cert:\\CurrentUser\\Root", cert_file.Name())).Run()
		return nil
	}

	// 尝试 certutil 工具安装到本地计算机根证书
	cmdCertutil := fmt.Sprintf("certutil -addstore -f \"ROOT\" \"%s\"", cert_file.Name())
	outputCertutil, errCertutil := exec.Command("cmd.exe", "/c", cmdCertutil).CombinedOutput()
	if errCertutil == nil {
		_ = exec.Command("powershell.exe", "-Command", fmt.Sprintf("Import-Certificate -FilePath '%s' -CertStoreLocation Cert:\\CurrentUser\\Root", cert_file.Name())).Run()
		return nil
	}

	// 若系统级安装失败，回退到当前用户
	cmdUser := fmt.Sprintf("Import-Certificate -FilePath '%s' -CertStoreLocation Cert:\\CurrentUser\\Root", cert_file.Name())
	_ = exec.Command("powershell.exe", "-Command", cmdUser).Run()

	errorMsg := fmt.Sprintf("证书未能安装到【本地计算机】受信任的根证书颁发机构！\n\n原因：需要管理员权限写入 LocalMachine 根证书存储。\n错误详情：%v / %v\n\n解决方案：\n1. 请右键程序选择【以管理员身份运行】。\n2. 或者手动安装证书：\n   - 打开当前目录的 internal/assets/certs/SunnyRoot.cer\n   - 点击'安装证书' -> 选择'本地计算机' (切勿选当前用户) -> 选择'受信任的根证书颁发机构' -> 确定完成。", string(output), string(outputCertutil))
	return errors.New(errorMsg)
}

func installCertificateInMacOS(cert_data []byte) error {
	certUser, err := macOSCertificateUser()
	if err != nil {
		return err
	}
	certFile, err := os.CreateTemp("/tmp", "wx_channel-root-ca-*.cer")
	if err != nil {
		return fmt.Errorf("没有创建证书的权限: %w", err)
	}
	certPath := certFile.Name()
	defer os.Remove(certPath)
	if _, err := certFile.Write(cert_data); err != nil {
		_ = certFile.Close()
		return fmt.Errorf("写入证书失败: %w", err)
	}
	if err := certFile.Close(); err != nil {
		return fmt.Errorf("生成证书失败: %w", err)
	}
	if err := os.Chmod(certPath, 0644); err != nil {
		return fmt.Errorf("设置证书权限失败: %w", err)
	}

	// 安装到当前用户的登录钥匙串并设置 trustRoot（不加 -d，避免强依赖系统钥匙串管理员权限）
	userKeychain := filepath.Join(certUser.HomeDir, "Library", "Keychains", "login.keychain-db")
	cmd := newMacOSSecurityCommand(certUser, "add-trusted-cert", "-r", "trustRoot", "-k", userKeychain, certPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		outText := strings.TrimSpace(string(output))
		if outText == "" {
			return fmt.Errorf("安装用户根证书失败: %w", err)
		}
		return fmt.Errorf("安装用户根证书失败: %w; output: %s", err, outText)
	}
	return nil
}

func InstallCertificate(cert_data []byte) error {
	os_env := runtime.GOOS
	switch os_env {
	case "linux":
		fmt.Println("Running on Linux")
	case "darwin":
		return installCertificateInMacOS(cert_data)
	case "windows":
		return installCertificateInWindows(cert_data)
	default:
		fmt.Printf("Running on %s\n", os_env)
	}
	return fmt.Errorf("unknown OS: %s", os_env)
}
