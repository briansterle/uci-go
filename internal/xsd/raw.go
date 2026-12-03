package xsd

import "encoding/xml"

// XSNS is the XML Schema namespace.
const XSNS = "http://www.w3.org/2001/XMLSchema"

// The raw* types mirror the XSD document structure one-to-one. Every type
// captures unknown attributes and child elements so the profile checker can
// reject constructs outside the UCI subset instead of silently dropping them.

type rawSchema struct {
	TargetNamespace string         `xml:"targetNamespace,attr"`
	Version         string         `xml:"version,attr"`
	Attrs           []xml.Attr     `xml:",any,attr"`
	Includes        []rawInclude   `xml:"http://www.w3.org/2001/XMLSchema include"`
	Imports         []rawInclude   `xml:"http://www.w3.org/2001/XMLSchema import"`
	Annotation      *rawAnnotation `xml:"http://www.w3.org/2001/XMLSchema annotation"`
	Elements        []rawElement   `xml:"http://www.w3.org/2001/XMLSchema element"`
	ComplexTypes    []rawComplex   `xml:"http://www.w3.org/2001/XMLSchema complexType"`
	SimpleTypes     []rawSimple    `xml:"http://www.w3.org/2001/XMLSchema simpleType"`
	Attributes      []rawAttribute `xml:"http://www.w3.org/2001/XMLSchema attribute"`
	Other           []rawAny       `xml:",any"`
}

type rawInclude struct {
	Namespace      string `xml:"namespace,attr"`
	SchemaLocation string `xml:"schemaLocation,attr"`
}

type rawAnnotation struct {
	Docs []string `xml:"http://www.w3.org/2001/XMLSchema documentation"`
}

type rawAny struct {
	XMLName xml.Name
}

type rawAttribute struct {
	Name string `xml:"name,attr"`
}

type rawElement struct {
	Name       string         `xml:"name,attr"`
	Type       string         `xml:"type,attr"`
	MinOccurs  string         `xml:"minOccurs,attr"`
	MaxOccurs  string         `xml:"maxOccurs,attr"`
	Default    *string        `xml:"default,attr"`
	Attrs      []xml.Attr     `xml:",any,attr"`
	Annotation *rawAnnotation `xml:"http://www.w3.org/2001/XMLSchema annotation"`
	Other      []rawAny       `xml:",any"`
}

type rawGroup struct {
	Attrs    []xml.Attr   `xml:",any,attr"`
	Elements []rawElement `xml:"http://www.w3.org/2001/XMLSchema element"`
	Other    []rawAny     `xml:",any"`
}

type rawComplex struct {
	Name           string             `xml:"name,attr"`
	Abstract       string             `xml:"abstract,attr"`
	Attrs          []xml.Attr         `xml:",any,attr"`
	Annotation     *rawAnnotation     `xml:"http://www.w3.org/2001/XMLSchema annotation"`
	Sequence       *rawGroup          `xml:"http://www.w3.org/2001/XMLSchema sequence"`
	Choice         *rawGroup          `xml:"http://www.w3.org/2001/XMLSchema choice"`
	ComplexContent *rawComplexContent `xml:"http://www.w3.org/2001/XMLSchema complexContent"`
	Other          []rawAny           `xml:",any"`
}

type rawComplexContent struct {
	Attrs     []xml.Attr    `xml:",any,attr"`
	Extension *rawExtension `xml:"http://www.w3.org/2001/XMLSchema extension"`
	Other     []rawAny      `xml:",any"`
}

type rawExtension struct {
	Base     string     `xml:"base,attr"`
	Attrs    []xml.Attr `xml:",any,attr"`
	Sequence *rawGroup  `xml:"http://www.w3.org/2001/XMLSchema sequence"`
	Choice   *rawGroup  `xml:"http://www.w3.org/2001/XMLSchema choice"`
	Other    []rawAny   `xml:",any"`
}

type rawSimple struct {
	Name        string          `xml:"name,attr"`
	Attrs       []xml.Attr      `xml:",any,attr"`
	Annotation  *rawAnnotation  `xml:"http://www.w3.org/2001/XMLSchema annotation"`
	Restriction *rawRestriction `xml:"http://www.w3.org/2001/XMLSchema restriction"`
	Other       []rawAny        `xml:",any"`
}

type rawFacet struct {
	Value      string         `xml:"value,attr"`
	Annotation *rawAnnotation `xml:"http://www.w3.org/2001/XMLSchema annotation"`
}

type rawRestriction struct {
	Base         string     `xml:"base,attr"`
	Enumerations []rawFacet `xml:"http://www.w3.org/2001/XMLSchema enumeration"`
	Patterns     []rawFacet `xml:"http://www.w3.org/2001/XMLSchema pattern"`
	Length       *rawFacet  `xml:"http://www.w3.org/2001/XMLSchema length"`
	MinLength    *rawFacet  `xml:"http://www.w3.org/2001/XMLSchema minLength"`
	MaxLength    *rawFacet  `xml:"http://www.w3.org/2001/XMLSchema maxLength"`
	MinInclusive *rawFacet  `xml:"http://www.w3.org/2001/XMLSchema minInclusive"`
	MaxInclusive *rawFacet  `xml:"http://www.w3.org/2001/XMLSchema maxInclusive"`
	MinExclusive *rawFacet  `xml:"http://www.w3.org/2001/XMLSchema minExclusive"`
	MaxExclusive *rawFacet  `xml:"http://www.w3.org/2001/XMLSchema maxExclusive"`
	WhiteSpace   *rawFacet  `xml:"http://www.w3.org/2001/XMLSchema whiteSpace"`
	Other        []rawAny   `xml:",any"`
}

func (a *rawAnnotation) docs() []string {
	if a == nil {
		return nil
	}
	return a.Docs
}
