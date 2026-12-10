package main

import (
	"crypto/sha256"
	"fmt"
	"strconv"
	"strings"
)

func typeCArtworkStoredName(campaign, key string) (string, error) {
	if _, _, paired := strings.Cut(key, "|"); paired {
		return fmt.Sprintf("type-c-%s-%x-front-back.pdf", campaign, sha256.Sum256([]byte(key))), nil
	}
	file, number, ok := strings.Cut(key, ":")
	page, err := strconv.Atoi(number)
	if !ok || err != nil || page < 1 {
		return "", fmt.Errorf("Invalid artwork assignment")
	}
	return fmt.Sprintf("type-c-%s-%s-page-%d.pdf", campaign, file, page), nil
}

// Catalogue products cannot use AdvancedKinds in PrintIQ. Preserve the kind
// breakdown in the single job's instructions, matching the combined PDF order.
func typeCKindManifest(product printIQSheetProduct) string {
	if len(product.Kinds) < 2 {
		return ""
	}
	manifest := []string{"Artwork PDF is ordered by kind; front then back for double-sided kinds."}
	page := 1
	for i, kind := range product.Kinds {
		name := strings.TrimSpace(kind.Name)
		if name == "" {
			name = fmt.Sprintf("Kind %d", i+1)
		}
		detail := fmt.Sprintf("%s: quantity %d", name, kind.Quantity)
		if kind.ArtworkImageID != "" {
			pages := strconv.Itoa(page)
			if strings.Contains(kind.ArtworkImageID, "|") {
				pages += "-" + strconv.Itoa(page+1)
				page++
			}
			detail += "; artwork pages " + pages
			page++
		}
		manifest = append(manifest, detail)
	}
	return strings.Join(manifest, "\n")
}
