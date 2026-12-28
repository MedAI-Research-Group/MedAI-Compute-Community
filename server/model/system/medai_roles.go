package system

import (
	"net/http"
	"slices"
	"strings"
)

const (
	MedAIAdminAuthority  = 888
	MedAILegacyAuthority = 9001
	MedAIMemberAuthority = 9002
	// Historical local accounts bearing this ID have no SSO member grant.
	MedAIReadOnlyAuthority = MedAIMemberAuthority
)

var medaiAuthorities = map[string]uint{
	"admin":    MedAIAdminAuthority,
	"member":   MedAIMemberAuthority,
	"readonly": MedAILegacyAuthority,
}

func MedAIAuthority(role string) uint {
	return medaiAuthorities[role]
}

func MedAIComputeRole(authorityID uint) string {
	for role, id := range medaiAuthorities {
		if id == authorityID {
			return role
		}
	}
	return ""
}

func IsMedAIAdminMenu(name string) bool {
	switch name {
	case "hostSystem", "hostFiles", "hostMonitor", "hostProcesses", "hostSsh", "hostDisk", "hostAudit", "portForward":
		return true
	default:
		return false
	}
}

func MedAIReadOnlyAPIs() [21][2]string {
	return [21][2]string{
		{"GET", "/instance/storageQuota"},
		{"POST", "/jwt/jsonInBlacklist"},
		{"POST", "/menu/getMenu"},
		{"GET", "/user/getUserInfo"},
		{"GET", "/user/localPassword"},
		{"POST", "/user/localPassword"},
		{"GET", "/system/hostMetrics"},
		{"GET", "/system/getJumpboxConfig"},
		{"POST", "/system/getJumpboxConfig"},
		{"GET", "/instance/getInstanceList"},
		{"GET", "/instance/findInstance"},
		{"GET", "/instance/getInstanceDataSource"},
		{"GET", "/instance/getAvailableNodes"},
		{"GET", "/instance/computeQuota"},
		{"GET", "/instance/files/list"},
		{"GET", "/instance/files/content"},
		{"GET", "/instance/files/raw"},
		{"GET", "/workDirectories/list"},
		{"GET", "/workDirectories/files/list"},
		{"GET", "/workDirectories/files/content"},
		{"GET", "/workDirectories/files/raw"},
	}
}

// MemberContainerAPIs also require a current SSO grant and ownership.
func MemberContainerAPIs() [][2]string {
	return [][2]string{
		{"GET", "/instance/transfers"},
		{"POST", "/instance/transfers"},
		{"PUT", "/instance/transfers"},
		{"GET", "/instance/gpuQueue"},
		{"GET", "/instance/gpuOptions"},
		{"GET", "/instance/gpuSharing"},
		{"POST", "/instance/gpuRecall"},
		{"POST", "/instance/gpuQueue"},
		{"GET", "/instance/gpuGrant"},
		{"POST", "/instance/gpuGrant"},
		{"GET", "/instance/shutdownPlan"},
		{"POST", "/instance/shutdownPlan"},
		{"GET", "/instance/training"},
		{"POST", "/instance/training"},
		{"POST", "/instance/jupyter"},
		{"POST", "/instance/tensorboard"},
		{"GET", "/instance/notices"},
		{"POST", "/instance/notices"},
		{"GET", "/instance/gpuUsage"},
		{"POST", "/instance/switchSpec"},
		{"GET", "/instance/switchProgress"},
		{http.MethodGet, "/instance/idle"},
		{http.MethodPost, "/instance/idle"},
		{"PUT", "/instance/files/content"},
		{"POST", "/instance/files/create"},
		{"POST", "/instance/files/mkdir"},
		{"POST", "/instance/files/rename"},
		{"POST", "/instance/files/upload"},
		{"DELETE", "/instance/files/delete"},
		{"PUT", "/workDirectories/files/content"},
		{"POST", "/workDirectories/files/create"},
		{"POST", "/workDirectories/files/mkdir"},
		{"POST", "/workDirectories/files/rename"},
		{"POST", "/workDirectories/files/upload"},
		{"DELETE", "/workDirectories/files/delete"},
		{http.MethodPost, "/instance/createInstance"},
		{http.MethodGet, "/instance/getContainerLogs"},
		{http.MethodGet, "/instance/terminal"},
		{"POST", "/instance/startInstance"},
		{"POST", "/instance/startContainer"},
		{"POST", "/instance/stopInstance"},
		{"POST", "/instance/stopContainer"},
		{"POST", "/instance/restartInstance"},
		{"POST", "/instance/restartContainer"},
		{"DELETE", "/instance/deleteInstance"},
		{"DELETE", "/instance/deleteInstanceByIds"},
		{http.MethodPost, "/instance/resetPassword"},
		{http.MethodPost, "/instance/revealPassword"},
		{"GET", "/instance/snapshots"}, {"POST", "/instance/snapshots"}, {"DELETE", "/instance/snapshots"}, {"POST", "/instance/dependencies"},
		{http.MethodGet, "/instance/sshKeys"},
		{http.MethodGet, "/instance/remoteSSH"},
		{http.MethodPost, "/instance/sshKeys"},
		{http.MethodDelete, "/instance/sshKeys"},
	}
}

func AllowsMedAIComputeAPI(authority uint, method, path string) bool {

	if path == "/instance/createInstance" {
		return method == http.MethodPost && authority == MedAIAdminAuthority
	}
	if strings.HasPrefix(path, "/hostSystem/") || (strings.HasPrefix(path, "/instance/files/") && method != http.MethodGet) ||
		(strings.HasPrefix(path, "/workDirectories/") && (method != http.MethodGet || path == "/workDirectories/copies")) {
		return authority == MedAIAdminAuthority
	}
	if authority != MedAIMemberAuthority && authority != MedAILegacyAuthority {
		return authority == MedAIAdminAuthority
	}
	apis := MedAIReadOnlyAPIs()
	return slices.Contains(apis[:], [2]string{method, path})
}
