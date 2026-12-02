package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const SettingKeyVirtualGroups = "virtual_groups"

const (
	virtualGroupIDPrefix             = "vg_"
	virtualGroupNameMaxLength        = 80
	virtualGroupDescriptionMaxLength = 300
)

var (
	ErrVirtualGroupNotFound = infraerrors.NotFound(
		"VIRTUAL_GROUP_NOT_FOUND",
		"virtual group not found",
	)
	ErrVirtualGroupNameExists = infraerrors.Conflict(
		"VIRTUAL_GROUP_NAME_EXISTS",
		"virtual group name already exists",
	)
	ErrVirtualGroupInvalid = infraerrors.BadRequest(
		"VIRTUAL_GROUP_INVALID",
		"virtual group is invalid",
	)
	ErrVirtualGroupMemberNotFound = infraerrors.BadRequest(
		"VIRTUAL_GROUP_MEMBER_NOT_FOUND",
		"virtual group member group not found",
	)
	ErrVirtualGroupConfigInvalid = infraerrors.New(
		http.StatusInternalServerError,
		"VIRTUAL_GROUP_CONFIG_INVALID",
		"virtual group configuration is invalid",
	)
)

type VirtualGroup struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	GroupIDs    []int64 `json:"group_ids"`
	SortOrder   int     `json:"sort_order"`
}

type VirtualGroupInput struct {
	Name        string
	Description string
	GroupIDs    []int64
	SortOrder   int
}

type virtualGroupSettingStore interface {
	GetValue(ctx context.Context, key string) (string, error)
	Set(ctx context.Context, key, value string) error
}

type virtualGroupMemberReader interface {
	GetByIDLite(ctx context.Context, id int64) (*Group, error)
}

type VirtualGroupService struct {
	settings virtualGroupSettingStore
	groups   virtualGroupMemberReader
}

func NewVirtualGroupService(settingRepo SettingRepository, groupRepo GroupRepository) *VirtualGroupService {
	return newVirtualGroupService(settingRepo, groupRepo)
}

func newVirtualGroupService(settings virtualGroupSettingStore, groups virtualGroupMemberReader) *VirtualGroupService {
	return &VirtualGroupService{settings: settings, groups: groups}
}

func (s *VirtualGroupService) List(ctx context.Context) ([]VirtualGroup, error) {
	groups, err := s.readAll(ctx)
	if err != nil {
		return nil, err
	}
	return groups, nil
}

func (s *VirtualGroupService) Create(ctx context.Context, input VirtualGroupInput) (*VirtualGroup, error) {
	groups, err := s.readAll(ctx)
	if err != nil {
		return nil, err
	}

	input, err = s.normalizeAndValidateInput(ctx, input)
	if err != nil {
		return nil, err
	}
	if hasVirtualGroupName(groups, input.Name, "") {
		return nil, ErrVirtualGroupNameExists
	}

	id, err := generateUniqueVirtualGroupID(groups)
	if err != nil {
		return nil, err
	}
	created := VirtualGroup{
		ID:          id,
		Name:        input.Name,
		Description: input.Description,
		GroupIDs:    input.GroupIDs,
		SortOrder:   input.SortOrder,
	}
	groups = append(groups, created)
	if err := s.writeAll(ctx, groups); err != nil {
		return nil, err
	}
	return &created, nil
}

func (s *VirtualGroupService) Update(ctx context.Context, id string, input VirtualGroupInput) (*VirtualGroup, error) {
	id = strings.TrimSpace(id)
	if !isValidVirtualGroupID(id) {
		return nil, ErrVirtualGroupInvalid.WithMetadata(map[string]string{"field": "id"})
	}

	groups, err := s.readAll(ctx)
	if err != nil {
		return nil, err
	}
	input, err = s.normalizeAndValidateInput(ctx, input)
	if err != nil {
		return nil, err
	}
	if hasVirtualGroupName(groups, input.Name, id) {
		return nil, ErrVirtualGroupNameExists
	}

	for i := range groups {
		if groups[i].ID != id {
			continue
		}
		updated := VirtualGroup{
			ID:          id,
			Name:        input.Name,
			Description: input.Description,
			GroupIDs:    input.GroupIDs,
			SortOrder:   input.SortOrder,
		}
		groups[i] = updated
		if err := s.writeAll(ctx, groups); err != nil {
			return nil, err
		}
		return &updated, nil
	}
	return nil, ErrVirtualGroupNotFound
}

func (s *VirtualGroupService) Delete(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if !isValidVirtualGroupID(id) {
		return ErrVirtualGroupInvalid.WithMetadata(map[string]string{"field": "id"})
	}

	groups, err := s.readAll(ctx)
	if err != nil {
		return err
	}

	next := make([]VirtualGroup, 0, len(groups))
	deleted := false
	for _, group := range groups {
		if group.ID == id {
			deleted = true
			continue
		}
		next = append(next, group)
	}
	if !deleted {
		return ErrVirtualGroupNotFound
	}
	return s.writeAll(ctx, next)
}

func (s *VirtualGroupService) readAll(ctx context.Context) ([]VirtualGroup, error) {
	if s == nil || s.settings == nil {
		return []VirtualGroup{}, nil
	}
	value, err := s.settings.GetValue(ctx, SettingKeyVirtualGroups)
	if err != nil {
		if errors.Is(err, ErrSettingNotFound) {
			return []VirtualGroup{}, nil
		}
		return nil, err
	}
	if strings.TrimSpace(value) == "" {
		return []VirtualGroup{}, nil
	}

	var groups []VirtualGroup
	if err := json.Unmarshal([]byte(value), &groups); err != nil {
		return nil, ErrVirtualGroupConfigInvalid.WithCause(err)
	}
	if groups == nil {
		groups = []VirtualGroup{}
	}
	for i := range groups {
		groups[i].Name = strings.TrimSpace(groups[i].Name)
		groups[i].Description = strings.TrimSpace(groups[i].Description)
		groups[i].GroupIDs = normalizeVirtualGroupIDs(groups[i].GroupIDs)
	}
	sortVirtualGroups(groups)
	return groups, nil
}

func (s *VirtualGroupService) writeAll(ctx context.Context, groups []VirtualGroup) error {
	if groups == nil {
		groups = []VirtualGroup{}
	}
	sortVirtualGroups(groups)
	data, err := json.Marshal(groups)
	if err != nil {
		return err
	}
	return s.settings.Set(ctx, SettingKeyVirtualGroups, string(data))
}

func (s *VirtualGroupService) normalizeAndValidateInput(ctx context.Context, input VirtualGroupInput) (VirtualGroupInput, error) {
	input.Name = strings.TrimSpace(input.Name)
	input.Description = strings.TrimSpace(input.Description)
	if input.Name == "" {
		return input, ErrVirtualGroupInvalid.WithMetadata(map[string]string{"field": "name"})
	}
	if len([]rune(input.Name)) > virtualGroupNameMaxLength {
		return input, ErrVirtualGroupInvalid.WithMetadata(map[string]string{"field": "name", "max_length": strconv.Itoa(virtualGroupNameMaxLength)})
	}
	if len([]rune(input.Description)) > virtualGroupDescriptionMaxLength {
		return input, ErrVirtualGroupInvalid.WithMetadata(map[string]string{"field": "description", "max_length": strconv.Itoa(virtualGroupDescriptionMaxLength)})
	}

	ids, err := normalizeAndValidateVirtualGroupIDs(input.GroupIDs)
	if err != nil {
		return input, err
	}
	if err := s.validateMemberGroupIDs(ctx, ids); err != nil {
		return input, err
	}
	input.GroupIDs = ids
	return input, nil
}

func (s *VirtualGroupService) validateMemberGroupIDs(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	if s == nil || s.groups == nil {
		return ErrVirtualGroupMemberNotFound
	}
	for _, id := range ids {
		if _, err := s.groups.GetByIDLite(ctx, id); err != nil {
			if errors.Is(err, ErrGroupNotFound) {
				return ErrVirtualGroupMemberNotFound.WithMetadata(map[string]string{"group_id": strconv.FormatInt(id, 10)})
			}
			return err
		}
	}
	return nil
}

func normalizeAndValidateVirtualGroupIDs(ids []int64) ([]int64, error) {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, ErrVirtualGroupInvalid.WithMetadata(map[string]string{"field": "group_ids"})
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

func normalizeVirtualGroupIDs(ids []int64) []int64 {
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func sortVirtualGroups(groups []VirtualGroup) {
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].SortOrder != groups[j].SortOrder {
			return groups[i].SortOrder < groups[j].SortOrder
		}
		if groups[i].Name != groups[j].Name {
			return groups[i].Name < groups[j].Name
		}
		return groups[i].ID < groups[j].ID
	})
}

func hasVirtualGroupName(groups []VirtualGroup, name string, exceptID string) bool {
	needle := strings.ToLower(strings.TrimSpace(name))
	for _, group := range groups {
		if group.ID == exceptID {
			continue
		}
		if strings.ToLower(strings.TrimSpace(group.Name)) == needle {
			return true
		}
	}
	return false
}

func isValidVirtualGroupID(id string) bool {
	return strings.HasPrefix(strings.TrimSpace(id), virtualGroupIDPrefix) && len(strings.TrimSpace(id)) > len(virtualGroupIDPrefix)
}

func generateUniqueVirtualGroupID(groups []VirtualGroup) (string, error) {
	existing := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		existing[group.ID] = struct{}{}
	}
	for i := 0; i < 16; i++ {
		id, err := generateVirtualGroupID()
		if err != nil {
			return "", err
		}
		if _, ok := existing[id]; !ok {
			return id, nil
		}
	}
	return "", infraerrors.New(http.StatusInternalServerError, "VIRTUAL_GROUP_ID_GENERATION_FAILED", "failed to generate virtual group id")
}

func generateVirtualGroupID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return virtualGroupIDPrefix + hex.EncodeToString(buf[:]), nil
}
