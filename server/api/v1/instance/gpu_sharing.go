package instance

import (
	"net/http"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	"github.com/flipped-aurora/gin-vue-admin/server/model/system"
	"github.com/flipped-aurora/gin-vue-admin/server/service/gpustatus"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
)

func (*InstanceApi) GPUSharing(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	actor := utils.GetUserID(c)
	admin := utils.GetUserAuthorityId(c) == system.MedAIAdminAuthority
	if actor == 0 || (!admin && (c.Request.Method != http.MethodGet || !utils.GetUserInfo(c).IsSelfServiceMember())) {
		response.NoPermission(c)
		return
	}
	if c.Request.Method == http.MethodPost {
		var in instance.GPUSharingInput
		if c.ShouldBindJSON(&in) != nil {
			response.FailWithMessage("请核对节点和显卡归属", c)
			return
		}
		data, err := instance.ChangeGPUSharing(c.Request.Context(), actor, in)
		if err != nil {
			response.FailWithMessage(err.Error(), c)
			return
		}
		response.OkWithData(data, c)
		return
	}
	data, err := instance.GPUSharing(c.Request.Context(), actor, admin)
	if err != nil {
		response.FailWithMessage("无法核对显卡归属，请稍后重试", c)
		return
	}
	if !admin {
		names := make(borrowerNames)
		for _, card := range data.Cards {
			if card.State == "borrowed" {
				names.add(card.NodeID, card.UUID, card.InstanceID)
			}
		}
		visible := names.visible(c)
		for i, card := range data.Cards {
			data.Cards[i].BorrowerName = visible[card.InstanceID]
		}
	}
	response.OkWithData(data, c)
}

// Reuse the dashboard's account and group checks after releasing provisionMu.
// A missing or stale identity must never prevent the owner from recalling a card.
type borrowerNames map[uint]*gpustatus.Snapshot

func (b borrowerNames) add(node uint, device string, id uint) {
	s := b[node]
	if s == nil {
		s = &gpustatus.Snapshot{NodeID: node, At: time.Now().UTC(), Devices: make(map[string]gpustatus.Device)}
		b[node] = s
	}
	s.Devices[device] = gpustatus.Device{State: "allocated", InstanceID: id}
}

func (b borrowerNames) visible(c *gin.Context) map[uint]string {
	names := make(map[uint]string)
	for _, s := range b {
		states, err := s.View(global.GVA_DB.WithContext(c.Request.Context()), utils.GetUserInfo(c), time.Now().UTC(), utils.PulseGPUWorkspace)
		if err == nil {
			for uuid, status := range states {
				names[s.Devices[uuid].InstanceID] = status.Owner
			}
		}
	}
	return names
}
