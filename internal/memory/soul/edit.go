package soul

import (
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
)

type Section string

const (
	SectionUserFact    Section = "user_fact"
	SectionInstruction Section = "instruction"
)

type Item struct {
	ID   string
	Text string
}

var ErrItemNotFound = errors.New("soul: item not found")

var ErrEmptyItem = errors.New("soul: item text is empty")

func DeriveItemID(section Section, text string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(section))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.TrimSpace(text)))
	return fmt.Sprintf("%s-%016x", section, h.Sum64())
}

func (s *Soul) sectionItems(section Section) (*[]string, error) {
	switch section {
	case SectionUserFact:
		return &s.User.Facts, nil
	case SectionInstruction:
		return &s.Instructions.Items, nil
	default:
		return nil, fmt.Errorf("soul: unknown section %q", section)
	}
}

func (s *Soul) Items(section Section) ([]Item, error) {
	src, err := s.sectionItems(section)
	if err != nil {
		return nil, err
	}
	out := make([]Item, 0, len(*src))
	for _, t := range *src {
		out = append(out, Item{ID: DeriveItemID(section, t), Text: t})
	}
	return out, nil
}

func (s *Soul) AddItem(section, text string) (string, error) {
	sec := Section(section)
	src, err := s.sectionItems(sec)
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", ErrEmptyItem
	}
	*src = append(*src, text)
	return DeriveItemID(sec, text), nil
}

func (s *Soul) EditItem(section, id, text string) (string, error) {
	sec := Section(section)
	src, err := s.sectionItems(sec)
	if err != nil {
		return "", err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", ErrEmptyItem
	}
	i, err := indexOfID(*src, sec, id)
	if err != nil {
		return "", err
	}
	(*src)[i] = text
	return DeriveItemID(sec, text), nil
}

func (s *Soul) RemoveItem(section, id string) error {
	sec := Section(section)
	src, err := s.sectionItems(sec)
	if err != nil {
		return err
	}
	i, err := indexOfID(*src, sec, id)
	if err != nil {
		return err
	}
	*src = append((*src)[:i], (*src)[i+1:]...)
	return nil
}

func indexOfID(items []string, section Section, id string) (int, error) {
	for i, t := range items {
		if DeriveItemID(section, t) == id {
			return i, nil
		}
	}
	return -1, fmt.Errorf("%w: %s/%s", ErrItemNotFound, section, id)
}
