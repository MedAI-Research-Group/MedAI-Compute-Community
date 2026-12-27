package imageregistry

import "github.com/flipped-aurora/gin-vue-admin/server/service/imageregistry"

type ApiGroup struct{ ImageRegistryApi }

var imageRegistryService = imageregistry.ImageRegistryService{}
