package filemanager

import (
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	files "github.com/flipped-aurora/gin-vue-admin/server/service/filemanager"
	"github.com/flipped-aurora/gin-vue-admin/server/service/instance"
	"github.com/flipped-aurora/gin-vue-admin/server/service/transfer"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"golang.org/x/sys/unix"
)

type OpenScope func(*gin.Context, bool) (*files.Scope, bool)

func Register(read, write *gin.RouterGroup, open OpenScope) {
	read.GET("list", func(c *gin.Context) {
		scope, writable := open(c, false)
		if scope == nil {
			return
		}
		defer scope.Close()
		hidden, _ := strconv.ParseBool(c.Query("showHidden"))
		result, err := scope.List(c.Query("path"), hidden, writable)
		if errors.Is(err, fs.ErrPermission) {
			response.FailWithMessage("服务账户没有读取或进入此目录的权限", c)
			return
		}
		respond(c, result, err)
	})
	read.GET("content", func(c *gin.Context) {
		scope, writable := open(c, false)
		if scope == nil {
			return
		}
		defer scope.Close()
		c.Header("Cache-Control", "no-store")
		result, err := scope.Read(c.Query("path"), c.Query("preview"), writable)
		respond(c, result, err)
	})
	read.GET("raw", func(c *gin.Context) {
		scope, _ := open(c, false)
		if scope == nil {
			return
		}
		defer scope.Close()
		file, entry, err := scope.Raw(c.Query("path"))
		if err != nil {
			respond(c, nil, err)
			return
		}
		defer file.Close()
		kind := "inline"
		if download, _ := strconv.ParseBool(c.Query("download")); download {
			kind = "attachment"
		}
		c.Header("Cache-Control", "private, no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy", "default-src 'none'; sandbox")
		c.Header("Content-Disposition", mime.FormatMediaType(kind, map[string]string{"filename": entry.Name}))
		c.Header("Content-Type", entry.MimeType)
		http.ServeContent(c.Writer, c.Request, entry.Name, entry.ModTime, file)
	})
	write.PUT("content", writeJSON(open, save))
	write.POST("create", writeJSON(open, func(scope *files.Scope, input change) (any, error) {
		return nil, scope.Create(input.Path, false)
	}))
	write.POST("mkdir", writeJSON(open, func(scope *files.Scope, input change) (any, error) {
		return nil, scope.Create(input.Path, true)
	}))
	write.POST("rename", writeJSON(open, func(scope *files.Scope, input change) (any, error) {
		return nil, scope.Rename(input.Path, input.Target)
	}))
	write.DELETE("delete", writeJSON(open, func(scope *files.Scope, input change) (any, error) {
		return nil, scope.Delete(input.Path)
	}))
	write.POST("upload", func(c *gin.Context) {
		scope, _ := open(c, true)
		if scope == nil {
			return
		}
		defer scope.Close()
		result, err := upload(c, scope)
		if err == nil {
			c.Set("auditFile", result.Path)
		}
		respond(c, result, err)
	})
}

type change struct {
	Path            string     `json:"path"`
	Target          string     `json:"target"`
	Content         string     `json:"content"`
	ExpectedModTime *time.Time `json:"expectedModTime"`
}

func save(scope *files.Scope, input change) (any, error) {
	return scope.Save(input.Path, input.Content, input.ExpectedModTime)
}

func writeJSON(open OpenScope, action func(*files.Scope, change) (any, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		scope, _ := open(c, true)
		if scope == nil {
			return
		}
		defer scope.Close()
		var input change
		if c.Request.Method == http.MethodPut && c.ContentType() == "text/plain" {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, files.TextLimit)
			text, err := io.ReadAll(c.Request.Body)
			if err != nil {
				respond(c, nil, files.ErrTextLimit)
				return
			}
			input.Path, input.Content = c.Query("path"), string(text)
			if value := c.Query("expectedModTime"); value != "" {
				stamp, err := time.Parse(time.RFC3339Nano, value)
				if err != nil {
					respond(c, nil, files.ErrPath)
					return
				}
				input.ExpectedModTime = &stamp
			}
		} else {
			limit := int64(64 << 10)
			if c.Request.Method == http.MethodPut {
				limit += files.TextLimit * 6
			}
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
			if err := c.ShouldBindJSON(&input); err != nil {
				response.FailWithMessage("文件操作参数无效或内容超出大小限制", c)
				return
			}
		}
		c.Set("auditFile", input.Path)
		result, err := action(scope, input)
		respond(c, result, err)
	}
}

func upload(c *gin.Context, scope *files.Scope) (files.Entry, error) {
	const requestLimit = files.UploadLimit + (1 << 20)
	if c.Request.ContentLength > requestLimit {
		return files.Entry{}, files.ErrUploadLimit
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, requestLimit)
	form, err := c.Request.MultipartReader()
	if err != nil {
		return files.Entry{}, files.ErrPath
	}
	part, err := form.NextPart()
	if err != nil {
		return files.Entry{}, err
	}
	if part.FormName() != "file" || part.FileName() == "" {
		return files.Entry{}, files.ErrPath
	}
	write := func(destination io.Writer) error {
		size, err := io.Copy(destination, io.LimitReader(part, files.UploadLimit+1))
		if err != nil {
			return err
		}
		if size > files.UploadLimit {
			return files.ErrUploadLimit
		}
		if _, err := form.NextPart(); err != io.EOF {
			if err == nil {
				err = files.ErrPath
			}
			return err
		}
		_, err = io.Copy(io.Discard, c.Request.Body)
		return err
	}
	parent := c.Query("path")
	if _, workspace := c.Get("workspaceDirectoryID"); !workspace {
		return scope.Upload(parent, part.FileName(), write)
	}
	base, err := files.UploadName(part.FileName())
	if err != nil || (parent != "" && !fs.ValidPath(parent)) {
		return files.Entry{}, files.ErrPath
	}
	name := path.Join(parent, base)
	c.Set("auditFile", name)
	u, err := transfer.OpenWorkspaceUpload(c.Request.Context(), utils.GetUserID(c), c.GetUint("workspaceDirectoryID"), name)
	if err != nil {
		return files.Entry{}, err
	}
	if err = u.Finish(write(u)); err != nil {
		return files.Entry{}, err
	}
	return files.Entry{Name: base, Path: name, Size: u.Size()}, nil
}

func respond(c *gin.Context, result any, err error) {
	var oversized *http.MaxBytesError
	reason, message := files.StorageFailure(err)
	switch {
	case err == nil:
		response.OkWithData(result, c)
	case reason != "":
		c.Set("auditReason", reason)
		response.FailWithMessage(message, c)
	case errors.Is(err, instance.ErrStorageQuota):
		c.Set("auditReason", "storage_quota_unavailable")
		response.FailWithMessage(instance.ErrStorageQuota.Error(), c)
	case errors.Is(err, transfer.ErrUploadSpace):
		c.Set("auditReason", "quota_exceeded")
		response.FailWithMessage(transfer.ErrUploadSpace.Error(), c)
	case errors.Is(err, instance.ErrWorkDirectoryAccess):
		response.NoPermission(c)
	case errors.Is(err, files.ErrConflict):
		c.JSON(http.StatusConflict, response.Response{Code: response.ERROR, Msg: err.Error()})
	case errors.As(err, &oversized), errors.Is(err, files.ErrUploadLimit):
		c.JSON(http.StatusRequestEntityTooLarge, response.Response{Code: response.ERROR, Msg: files.ErrUploadLimit.Error()})
	case errors.Is(err, fs.ErrPermission), errors.Is(err, unix.EROFS):
		response.FailWithMessage("系统权限受限，目录或文件只读或无法访问", c)
	case errors.Is(err, fs.ErrNotExist):
		c.Set("auditReason", "file_not_found")
		response.FailWithMessage("文件或目录不存在", c)
	case errors.Is(err, unix.ENOTDIR):
		response.FailWithMessage("路径不是目录", c)
	case errors.Is(err, fs.ErrExist):
		response.FailWithMessage(files.ErrExists.Error(), c)
	case files.IsUserError(err):
		response.FailWithMessage(err.Error(), c)
	default:
		response.FailWithMessage("文件操作失败，请检查路径和系统权限", c)
	}
}
